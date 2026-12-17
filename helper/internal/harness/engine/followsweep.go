package engine

import (
	"context"
	"errors"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// followGrace keeps a follow file of a session the session list does not
// name yet: one created just now.
const followGrace = time.Minute

// restorables is implemented by a session list that also knows the
// sessions a restart ended and that can be restored.
type restorables interface {
	Restorable(ctx context.Context) ([]wire.RestorableSession, error)
}

// sweepFollows deletes what is remembered under run/follow-<session>.*
// for sessions that no longer exist: ones removed while the helper was
// not running (Forget removes the rest). Only a definite "not found"
// counts; a session list that cannot be read keeps everything. A session
// a restart ended keeps its files while it can be restored: a restore
// goes back to the conversation they name. It runs in its own goroutine
// from New, so it is given the values it needs rather than reading the
// engine's config.
func sweepFollows(ctx context.Context, sessions Sessions, togoHome string, now func() time.Time) {
	if sessions == nil || togoHome == "" {
		return
	}
	keep := map[string]bool{}
	if r, ok := sessions.(restorables); ok {
		rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		list, err := r.Restorable(rctx)
		cancel()
		if err != nil {
			return
		}
		for _, s := range list {
			keep[s.ID] = true
		}
	}
	for id, at := range source.FollowSessions(togoHome) {
		if now().Sub(at) < followGrace || keep[id] {
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_, err := sessions.Resolve(rctx, id)
		cancel()
		if errors.Is(err, session.ErrNotFound) {
			source.RemoveFollows(togoHome, id)
		}
	}
}
