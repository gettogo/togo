package session

import (
	"context"
	"fmt"

	"github.com/gettogo/togo/helper/internal/panelock"
)

// A session id can have several starts (Session.Run): a restore makes a
// new tmux session under the id of one a restart ended, and a relaunch
// puts a new process in its pane. One rule keeps an operation from acting
// on a start it did not look at:
//
//   - Whatever creates or replaces a start under an id that existed
//     (Restore's tmux session, Relaunch's and RelaunchWith's respawn)
//     does it, and writes its record, holding the id's pane lock
//     (panelock).
//   - Whatever looks at a session and acts on what it saw (a reply, keys,
//     an answer, a relaunch, a mute, a rename) looks and acts under that
//     same lock, without letting go between.
//
// Under it run only tmux calls and launch preparation, each with a
// timeout of its own, and the session record; nothing waits for the
// registry of starts, another goroutine or a lock someone holds while
// waiting for the pane. Lock order: the bib lock (LockFile), the pane,
// the record's lock.

// holdPane takes session id's pane for one look and the act that follows
// it. A request that ends while it waits gets panelock.ErrBusy.
func (s *Service) holdPane(ctx context.Context, id string) (context.Context, func(), error) {
	return panelock.Acquire(ctx, id)
}

// underPane runs fn holding session id's pane. A wait for it that ends
// with the request is panelock.ErrBusy, and fn does not run.
func (s *Service) underPane(ctx context.Context, id string, fn func(context.Context) error) error {
	ctx, release, err := s.holdPane(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	return fn(ctx)
}

// sameStart returns id's session when it is still start run, and
// ErrNotFound when another start has taken its place. The caller holds
// the pane.
func (s *Service) sameStart(ctx context.Context, id string, run int) (Session, error) {
	sess, err := s.find(ctx, id)
	if err != nil {
		return Session{}, err
	}
	if sess.Run != run {
		return Session{}, fmt.Errorf("%w: %s was started again", ErrNotFound, id)
	}
	return sess, nil
}
