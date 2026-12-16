package engine

import (
	"context"
	"net/url"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source/httpsrc"
	"github.com/gettogo/togo/helper/internal/harness/spec"
	"github.com/gettogo/togo/helper/internal/panelock"
)

// PromptInterrupt pins the version 1 interrupt to this process. Unlike a
// prompt it needs neither the editor nor a readable transcript.
type PromptInterrupt struct {
	session *sess
	process PromptProcess
	agent   string
}

func (e *Engine) PromptInterrupt(ctx context.Context, id, agent string, p PromptProcess) *PromptInterrupt {
	e.mu.Lock()
	s := e.sessions[id]
	e.mu.Unlock()
	if s == nil || e.cfg.Typist == nil {
		return nil
	}
	stop := &PromptInterrupt{session: s, process: p, agent: agent}
	if !stop.live(ctx) {
		return nil
	}
	return stop
}

func (i *PromptInterrupt) live(ctx context.Context) bool {
	s, p := i.session, i.process
	s.mu.Lock()
	env, chat, ad := s.env, s.conv, s.ad
	s.mu.Unlock()
	if ad == nil || ad.origin != "built-in" || s.ctx.Err() != nil || ctx.Err() != nil {
		return false
	}
	if _, ok := ad.Actions[harness.ActionInterrupt]; !ok {
		return false
	}
	if s.claudeCode() {
		s.mu.Lock()
		path := s.claudePathLocked(p.Native)
		s.mu.Unlock()
		return i.agent == "claude" && path != "" && (chat == "" || chat == p.Native) && !s.relaunching.Load() && p.live(ctx, env)
	}
	if s.openCode2() {
		return (i.agent == "opencode" || i.agent == "opencode2") && chat == p.Native &&
			validOpenCodeID(chat) && !s.relaunching.Load() && p.live(ctx, env)
	}
	return i.agent == "pi" && ad.Adapter.Adapter == "pi" && (chat == "" || p.Native == "" || chat == p.Native) && p.live(ctx, env)
}

// InterruptRun bypasses the pane and typing locks. Mark the writer
// stopped before Escape, even for an in-memory typist.
func (i *PromptInterrupt) InterruptRun(ctx context.Context, valid func() bool) (attempted bool, err error) {
	s := i.session
	if !valid() || !i.live(ctx) {
		return false, errNotSent
	}
	panelock.Stop(s.id)
	if s.ctx.Err() != nil {
		return false, errNotSent
	}
	if s.claudeCode() {
		// Background agents may need the adapter's extra stop chord.
		// Check the same run again before each additional press.
		k := s.ad.Actions[harness.ActionInterrupt].Keys
		if k == nil {
			return false, errNotSent
		}
		res, stopErr := s.e.stopWith(ctx, s, k, func(keys ...string) error {
			if !valid() || !i.live(ctx) {
				return errNotSent
			}
			attempted = true
			return s.e.stopKeys(ctx, s, keys...)
		})
		if stopErr != nil {
			return attempted, stopErr
		}
		if !attempted || res.Result == harness.ResultFailed {
			return attempted, errNotSent
		}
	} else if s.openCode2() {
		// Address the claimed chat on the captured endpoint. Resolving by
		// session id again could interrupt the replacement after a resume.
		s.mu.Lock()
		env := s.env
		s.mu.Unlock()
		_, err = httpsrc.Do(ctx, env, spec.HTTP{Method: "POST", Path: "/api/session/" + url.PathEscape(i.process.Native) + "/interrupt"})
	} else {
		err = s.e.stopKeys(ctx, s, "Escape")
	}
	if err == nil {
		s.mu.Lock()
		s.awaitReply = false
		s.mu.Unlock()
	}
	return true, err
}
