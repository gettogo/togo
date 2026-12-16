package store

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// step lets a test stop the process at a named point between the parts of a
// transaction. It does nothing unless a test sets stepHook.
var stepHook func(name string)

func step(name string) {
	if stepHook != nil {
		stepHook(name)
	}
}

// newEpoch starts a new history for the file. Cursors from the old one stop
// working because they carry the old epoch, and outstanding work is set
// aside: queued work is withdrawn rather than sent from a file that may be
// out of date, a claim may already have been typed so it is uncertain, and
// a request nobody has closed can no longer be trusted to be open.
func (s *Store) newEpoch(tx *wtx) error {
	s.epoch = s.opts.NewID()
	if err := tx.setMeta("epoch", s.epoch); err != nil {
		return err
	}
	if _, err := tx.exec(`DELETE FROM event`); err != nil {
		return err
	}
	queued, err := tx.effectIDs(`state = 'queued'`)
	if err != nil {
		return err
	}
	for _, id := range queued {
		if err := tx.withdrawEffect(id, "restored"); err != nil {
			return err
		}
	}
	claimed, err := tx.effectIDs(`state = 'claimed'`)
	if err != nil {
		return err
	}
	for _, id := range claimed {
		if err := tx.markUncertain(id, reasonDeliveryUnknown); err != nil {
			return err
		}
	}
	ids, err := tx.strings(`SELECT id FROM request WHERE state IN ('open', 'claimed')`)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := tx.setRequestState(id, "uncertain", ""); err != nil {
			return err
		}
	}
	return nil
}

// Backup writes a consistent copy of the open file to path with SQLite's
// own VACUUM INTO. The copy is private to the owner.
func (s *Store) Backup(ctx context.Context, path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.backupTo(ctx, path)
}

func (s *Store) backupTo(ctx context.Context, path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	f.Close()
	// A plain name is taken literally by VACUUM INTO, whatever it contains.
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, path); err != nil {
		os.Remove(path)
		return unavailable("backup", err)
	}
	return nil
}

// Restore replaces the workspace with a backup and opens it under a new
// epoch before anything else can read it, so no client mistakes the old
// history for the current one. The backup file itself is not changed.
func Restore(ctx context.Context, opts Options, backup string) (*Store, error) {
	version, err := schemaVersionOf(ctx, backup)
	if err != nil {
		return nil, fmt.Errorf("restore: read backup: %w", err)
	}
	if version > latestVersion() {
		return nil, fmt.Errorf("%w: backup version %d", ErrNewerSchema, version)
	}
	if opts, err = prepare(opts); err != nil {
		return nil, err
	}
	lock, err := takeLock(filepath.Join(opts.Dir, lockName))
	if err != nil {
		return nil, err
	}
	path := filepath.Join(opts.Dir, dbName)
	if err := copyInto(backup, path); err != nil {
		lock.Close()
		return nil, fmt.Errorf("restore: %w", err)
	}
	// The lock record names the replaced history, so the first start sees a
	// different epoch and begins a new one.
	if err := lock.Truncate(0); err != nil {
		lock.Close()
		return nil, fmt.Errorf("restore: %w", err)
	}
	if _, err := lock.WriteAt([]byte("restored 0\n"), 0); err != nil {
		lock.Close()
		return nil, fmt.Errorf("restore: %w", err)
	}
	return openLocked(ctx, opts, lock)
}

// copyInto writes src beside dst and renames it into place, after removing
// the old file's log so SQLite cannot replay it into the restored copy.
func copyInto(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".restore"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	out.Close()
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(dst + suffix); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return os.Rename(tmp, dst)
}
