package store

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const stagedSuffix = ".restore"

// Restore replaces the workspace with a backup. The copy is staged beside
// the live file and given its new epoch, with its unfinished work set
// aside, before it is renamed into place, so no state the file can be
// found in passes the old history off as the current one. Until the
// rename the live file is untouched, and a staged copy left by an
// interrupted restore is discarded at the next open. The backup itself is
// not changed.
func Restore(ctx context.Context, opts Options, backup string) (*Store, error) {
	version, err := opts.schemaVersionOf(ctx, backup)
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
	live := filepath.Join(opts.Dir, dbName)
	if err := restoreInto(ctx, opts, backup, version, live); err != nil {
		lock.Close()
		return nil, fmt.Errorf("restore: %w", err)
	}
	return openLocked(ctx, opts, lock)
}

func restoreInto(ctx context.Context, opts Options, backup string, version int, live string) error {
	staged := live + stagedSuffix
	if err := copyFile(backup, staged); err != nil {
		return err
	}
	if err := stage(ctx, opts, staged, version); err != nil {
		os.Remove(staged)
		return err
	}
	step("restore.staged")
	// Fold the live file's log into it first. Deleting the log instead would
	// lose its last commits if the restore stopped before the rename, and a
	// log left beside the restored file would be replayed into it.
	if err := opts.checkpoint(ctx, live); err != nil {
		os.Remove(staged)
		return err
	}
	step("restore.checkpointed")
	if err := os.Rename(staged, live); err != nil {
		return err
	}
	if err := syncDir(filepath.Dir(live)); err != nil {
		return err
	}
	step("restore.renamed")
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(live + suffix); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// stage brings the staged copy up to date and starts its new epoch inside
// it, in an ordinary rollback journal so the file stands alone.
func stage(ctx context.Context, opts Options, path string, version int) error {
	db, err := sql.Open("sqlite", opts.databaseURI(path)+"&_pragma=foreign_keys(1)&_pragma=synchronous(FULL)&_pragma=fullfsync(1)&_txlock=immediate")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `PRAGMA journal_mode=DELETE`); err != nil {
		return unavailable("stage", err)
	}
	s := &Store{opts: opts, db: db, notify: make(chan struct{})}
	if err := s.migrateFile(ctx, version, false); err != nil {
		return err
	}
	return s.write(ctx, func(tx *wtx) error { return s.newEpoch(tx) })
}

// checkpoint folds a file's write-ahead log into it and empties the log.
func (opts Options) checkpoint(ctx context.Context, path string) error {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	}
	db, err := sql.Open("sqlite", opts.databaseURI(path))
	if err != nil {
		return err
	}
	defer db.Close()
	var busy, frames, done int
	if err := db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &frames, &done); err != nil {
		return unavailable("checkpoint", err)
	}
	if busy != 0 {
		return fmt.Errorf("%w: checkpoint of the live file did not finish", ErrUnavailable)
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
