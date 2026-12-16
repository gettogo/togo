package engine

import (
	"context"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/panelock"
)

// InterruptRun targets the Pi process already holding this run. Do not
// resolve the session again after claiming a stop: its new process could
// already be running a different turn.
func (t *PiTarget) InterruptRun(ctx context.Context, p PiProcess, valid func() bool, claim func() error) (attempted bool, err error) {
	s := t.s
	w := typingLock(s.id)
	if !w.TryLock() {
		return false, harness.ErrBusy
	}
	defer w.Unlock()
	ctx, release, ok := panelock.TryAcquire(context.WithValue(ctx, dispatchKey{}, t.token), s.id)
	if !ok {
		return false, harness.ErrBusy
	}
	defer release()
	ready := func() bool {
		v, err := s.piSource()
		return err == nil && v.conv == p.Native && p.live(ctx, v.env) && valid() && t.Current() && currentTarget(ctx, s.id)
	}
	if !ready() {
		return false, errNotSent
	}
	if err := claim(); err != nil {
		return false, err
	}
	if !ready() {
		return false, errNotSent
	}
	// The built-in Pi interrupt is a single Escape.
	err = s.e.stopKeys(ctx, s, "Escape")
	if err == nil {
		s.mu.Lock()
		s.awaitReply = false
		s.mu.Unlock()
	}
	return true, err
}
