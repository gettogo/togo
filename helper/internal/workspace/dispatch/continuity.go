package dispatch

import (
	"context"
	"errors"
	"time"
)

// QueueTokens lives with the terminal, outside both the helper and its
// database. The exclusive prompt target serializes access for one session.
type QueueTokens interface {
	QueueToken(ctx context.Context, session string) (string, error)
	RetireQueue(ctx context.Context, session string) error
}

// A normal helper shutdown leaves the live queue intact. A store failure
// gives input back to version 1 and breaks continuity even if the same
// agent process survives until storage comes back.
func (l *Lane) storageFailure(err error) {
	if l.enabled.Swap(false) {
		close(l.closed)
		l.release(err)
	}
}

func (l *Lane) release(err error) {
	if err == nil || errors.Is(err, context.Canceled) {
		l.target.Handback()
		return
	}
	// Never hand back a live terminal with the old stamp still valid.
	// If tmux itself is down keep only this target fenced until it
	// answers or disappears. Stop and unrelated sessions stay usable.
	revoke := func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		return l.bind.RetireQueue(ctx, l.initial.SessionID) == nil
	}
	if revoke() {
		l.target.Handback()
		return
	}
	go func() {
		for l.target.Current() {
			time.Sleep(time.Second)
			if l.target.Current() && revoke() {
				break
			}
		}
		l.target.Handback()
	}()
}
