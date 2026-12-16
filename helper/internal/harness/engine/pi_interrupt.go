package engine

import (
	"context"

	"github.com/gettogo/togo/helper/internal/panelock"
)

// InterruptRun targets the Pi process already holding this run. Do not
// resolve the session again after claiming a stop: its new process could
// already be running a different turn.
func (t *PiTarget) InterruptRun(ctx context.Context, p PiProcess, valid func() bool) (attempted bool, err error) {
	s := t.s
	v, err := s.piSource()
	if err != nil || v.conv != p.Native || !p.live(ctx, v.env) || !valid() || !t.Current() {
		return false, errNotSent
	}
	// Stop bypasses both locks. The existing writer must see the stop
	// before it can send the next key, even for an in-memory typist.
	panelock.Stop(s.id)
	if !t.Current() {
		return false, errNotSent
	}
	err = s.e.stopKeys(ctx, s, "Escape")
	if err == nil {
		s.mu.Lock()
		s.awaitReply = false
		s.mu.Unlock()
	}
	return true, err
}
