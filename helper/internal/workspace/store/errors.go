package store

import (
	"errors"
	"fmt"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

var (
	// ErrLocked means another process already owns the workspace.
	ErrLocked = errors.New("workspace store is open in another process")
	// ErrNewerSchema means the file was written by a newer helper. It is left as it is.
	ErrNewerSchema = errors.New("workspace store was written by a newer helper")
	// ErrUnavailable means a write could not commit: the disk is full, the
	// file is locked by another program or the file system failed. Nothing
	// was accepted, claimed or announced. Reads may still work.
	ErrUnavailable = errors.New("workspace store cannot commit")
	// ErrCommandReused means a command ID came back with another intent. The
	// original receipt is unchanged and nothing else was written.
	ErrCommandReused = errors.New("command id reused with another intent")
	// ErrCursorExpired means events after the cursor are no longer kept, or
	// the cursor belongs to another epoch. Read a new snapshot.
	ErrCursorExpired = errors.New("cursor expired")
	// ErrBatchTooLarge means the changes since a cursor do not fit the
	// frame. The follower needs a new snapshot.
	ErrBatchTooLarge = errors.New("batch over the frame limit")
	// ErrPageExpired means a snapshot page token can no longer be honoured.
	ErrPageExpired = errors.New("snapshot page expired")
	// ErrNotFound means the record asked for does not exist.
	ErrNotFound = errors.New("not found")
	// ErrStaleRevision means a body was asked for at a revision that has since changed.
	ErrStaleRevision = errors.New("revision changed")
	// ErrStaleReading means a source reading did not start where the last one ended.
	ErrStaleReading = errors.New("source reading does not continue the recorded position")
	// ErrNotRecovered means dispatch was asked for before start-up reconciliation.
	ErrNotRecovered = errors.New("start-up reconciliation has not run")
	// ErrInvalid means the input is malformed. Its text names fields, never their values.
	ErrInvalid = errors.New("invalid input")
)

func invalid(what string) error { return fmt.Errorf("%w: %s", ErrInvalid, what) }

// unavailable marks failures that come from the file or the disk rather than
// from the request, so callers can say once that the store cannot commit.
func unavailable(op string, err error) error {
	if err == nil {
		return nil
	}
	var e *sqlite.Error
	if errors.As(err, &e) {
		switch e.Code() & 0xff {
		case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED, sqlite3.SQLITE_FULL, sqlite3.SQLITE_IOERR,
			sqlite3.SQLITE_READONLY, sqlite3.SQLITE_CANTOPEN, sqlite3.SQLITE_NOMEM, sqlite3.SQLITE_CORRUPT:
			return fmt.Errorf("%w: %s: %v", ErrUnavailable, op, err)
		}
	}
	return fmt.Errorf("%s: %w", op, err)
}
