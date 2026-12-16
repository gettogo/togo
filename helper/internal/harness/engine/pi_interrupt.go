package engine

import (
	"context"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/panelock"
)

// PiInterrupt pins the version 1 interrupt to this process. Unlike a
// prompt it needs neither the editor nor a readable transcript.
type PiInterrupt struct {
	session *sess
	process PiProcess
}

func (e *Engine) PiInterrupt(ctx context.Context, id string, p PiProcess) *PiInterrupt {
	e.mu.Lock()
	s := e.sessions[id]
	e.mu.Unlock()
	if s == nil || e.cfg.Typist == nil {
		return nil
	}
	stop := &PiInterrupt{session: s, process: p}
	if !stop.live(ctx) {
		return nil
	}
	return stop
}

func (i *PiInterrupt) live(ctx context.Context) bool {
	s, p := i.session, i.process
	s.mu.Lock()
	env, chat, ad := s.env, s.conv, s.ad
	s.mu.Unlock()
	if ad == nil || ad.origin != "built-in" || ad.Adapter.Adapter != "pi" || s.ctx.Err() != nil || ctx.Err() != nil {
		return false
	}
	if _, ok := ad.Actions[harness.ActionInterrupt]; !ok {
		return false
	}
	return (chat == "" || p.Native == "" || chat == p.Native) && p.live(ctx, env)
}

// InterruptRun bypasses the pane and typing locks. Mark the writer
// stopped before Escape, even for an in-memory typist.
func (i *PiInterrupt) InterruptRun(ctx context.Context, valid func() bool) (attempted bool, err error) {
	s := i.session
	if !valid() || !i.live(ctx) {
		return false, errNotSent
	}
	panelock.Stop(s.id)
	if s.ctx.Err() != nil {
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
