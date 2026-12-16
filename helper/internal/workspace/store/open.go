// Package store is the durable record behind the workspace stream: one
// SQLite file that only the daemon opens. Every change commits together
// with the event batch that announces it, so after a crash a reader sees
// either all of a change or none of it.
//
// Nothing in here types, calls or reads an agent. The caller passes in the
// clock, new IDs, the source readings and the outcome of each dispatch; the
// store decides what may happen next and remembers what did.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	_ "modernc.org/sqlite"
)

const (
	dbName   = "workspace.db"
	lockName = "workspace.lock"
)

// Options configures Open. Now and NewID are required so tests and the
// daemon control time and identity.
type Options struct {
	// Dir is the workspace folder, normally $TOGO_HOME/workspace.
	Dir string
	// HostID is written once, when the file is created.
	HostID string
	Now    func() time.Time
	// NewID returns an ID unique for the life of the file.
	NewID func() string
	// BusyTimeout bounds how long a write waits for another program that
	// holds the file. Zero means five seconds.
	BusyTimeout time.Duration
	// Retention keeps events this long and at most MaxEvents batches. Zero
	// means seven days and 50,000.
	Retention time.Duration
	MaxEvents int64
}

// Store is the open workspace. Its methods are safe for concurrent use.
type Store struct {
	opts Options
	lock *os.File
	db   *sql.DB // the one writing connection
	read *sql.DB // a small pool of readers
	mu   sync.Mutex

	hostID      string
	epoch       string
	incarnation int64
	recovered   atomic.Bool

	nmu    sync.Mutex
	notify chan struct{}
}

// Open takes the workspace lock, brings the schema forward and starts a new
// incarnation. A second writer gets ErrLocked; a newer file gets ErrNewerSchema.
func Open(ctx context.Context, opts Options) (*Store, error) {
	opts, err := prepare(opts)
	if err != nil {
		return nil, err
	}
	lock, err := takeLock(filepath.Join(opts.Dir, lockName))
	if err != nil {
		return nil, err
	}
	return openLocked(ctx, opts, lock)
}

func prepare(opts Options) (Options, error) {
	if opts.Dir == "" || opts.Now == nil || opts.NewID == nil {
		return opts, invalid("options need Dir, Now and NewID")
	}
	if opts.BusyTimeout == 0 {
		opts.BusyTimeout = 5 * time.Second
	}
	if opts.Retention == 0 {
		opts.Retention = 7 * 24 * time.Hour
	}
	if opts.MaxEvents == 0 {
		opts.MaxEvents = 50_000
	}
	if err := os.MkdirAll(opts.Dir, 0o700); err != nil {
		return opts, fmt.Errorf("workspace folder: %w", err)
	}
	if err := os.Chmod(opts.Dir, 0o700); err != nil {
		return opts, fmt.Errorf("workspace folder: %w", err)
	}
	return opts, nil
}

func openLocked(ctx context.Context, opts Options, lock *os.File) (*Store, error) {
	s := &Store{opts: opts, lock: lock, notify: make(chan struct{})}
	if err := s.open(ctx); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func takeLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("workspace lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, fmt.Errorf("workspace lock: %w", err)
	}
	return f, nil
}

func (s *Store) open(ctx context.Context) error {
	path := filepath.Join(s.opts.Dir, dbName)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("workspace file: %w", err)
	}
	info, err := f.Stat()
	f.Close()
	if err != nil {
		return fmt.Errorf("workspace file: %w", err)
	}
	version := 0
	if info.Size() > 0 {
		if version, err = schemaVersionOf(ctx, path); err != nil {
			return unavailable("read schema version", err)
		}
	}
	if version > latestVersion() {
		return fmt.Errorf("%w: file version %d, helper knows %d", ErrNewerSchema, version, latestVersion())
	}
	busy := strconv.FormatInt(s.opts.BusyTimeout.Milliseconds(), 10)
	base := fileURI(path) + "?_pragma=busy_timeout(" + busy + ")&_pragma=foreign_keys(1)"
	// On macOS fsync leaves data in the drive's cache, so a commit reported
	// as durable could be lost to a power cut; fullfsync asks the drive to
	// write it. Other systems ignore it.
	if s.db, err = sql.Open("sqlite", base+"&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=fullfsync(1)&_pragma=checkpoint_fullfsync(1)&_txlock=immediate"); err != nil {
		return err
	}
	s.db.SetMaxOpenConns(1)
	s.db.SetMaxIdleConns(1)
	s.db.SetConnMaxLifetime(0)
	if s.read, err = sql.Open("sqlite", base+"&_pragma=query_only(1)"); err != nil {
		return err
	}
	s.read.SetMaxOpenConns(4)
	if err := s.migrate(ctx, version); err != nil {
		return err
	}
	return s.begin(ctx)
}

// begin reads or creates the identity, opens a new incarnation and records
// it beside the lock. A file whose epoch or incarnation is behind that
// record was restored or rolled back underneath us, so it gets a new epoch
// and its outstanding work is set aside.
func (s *Store) begin(ctx context.Context) error {
	seenEpoch, seenInc := s.readLockRecord()
	return s.write(ctx, func(tx *wtx) error {
		meta, err := readMeta(tx)
		if err != nil {
			return err
		}
		s.hostID, s.epoch = meta["host"], meta["epoch"]
		s.incarnation, _ = strconv.ParseInt(meta["incarnation"], 10, 64)
		if s.hostID == "" {
			if s.hostID = s.opts.HostID; s.hostID == "" {
				s.hostID = s.opts.NewID()
			}
			if err := tx.setMeta("host", s.hostID); err != nil {
				return err
			}
		}
		rolledBack := seenEpoch != "" && s.epoch != "" && (seenEpoch != s.epoch || s.incarnation < seenInc)
		if s.epoch == "" || rolledBack {
			if err := s.newEpoch(tx); err != nil {
				return err
			}
		}
		s.incarnation++
		return tx.setMeta("incarnation", strconv.FormatInt(s.incarnation, 10))
	}, s.writeLockRecord)
}

func readMeta(tx *wtx) (map[string]string, error) {
	rows, err := tx.QueryContext(tx.ctx, `SELECT name, value FROM meta`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	meta := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		meta[k] = v
	}
	return meta, rows.Err()
}

func (s *Store) readLockRecord() (string, int64) {
	b := make([]byte, 256)
	n, _ := s.lock.ReadAt(b, 0)
	fields := strings.Fields(string(b[:n]))
	if len(fields) != 2 {
		return "", 0
	}
	inc, _ := strconv.ParseInt(fields[1], 10, 64)
	return fields[0], inc
}

// writeLockRecord runs after the commit; a crash before it only means the
// next start sees an older incarnation in the record, which is no rollback.
func (s *Store) writeLockRecord() {
	rec := s.epoch + " " + strconv.FormatInt(s.incarnation, 10) + "\n"
	if s.lock.Truncate(0) == nil {
		s.lock.WriteAt([]byte(rec), 0)
		s.lock.Sync()
	}
}

// HostID names this machine's workspace. It never changes for a file.
func (s *Store) HostID() string { return s.hostID }

// Epoch names this history of the file. A client that sees it change must
// drop its cursors and review its own unfinished commands.
func (s *Store) Epoch() string { return s.epoch }

// Close releases the database and then the lock.
func (s *Store) Close() error {
	var errs []error
	if s.read != nil {
		errs = append(errs, s.read.Close())
	}
	if s.db != nil {
		errs = append(errs, s.db.Close())
	}
	if s.lock != nil {
		errs = append(errs, s.lock.Close())
	}
	return errors.Join(errs...)
}

// fileURI names a file for SQLite as a URI, so query parameters can follow
// it. Every byte outside the unreserved set is percent-encoded: a ? or #
// in a folder name would otherwise end the path, and a % would start an
// escape, and either would open some other file.
func fileURI(path string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	b.WriteString("file:")
	for i := 0; i < len(path); i++ {
		c := path[i]
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', strings.IndexByte("/-._~", c) >= 0:
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&15])
		}
	}
	return b.String()
}
