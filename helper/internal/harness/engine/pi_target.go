package engine

import (
	"context"
	"errors"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/panelock"
)

// PromptRoute admits legacy requests to the same queue as workspace sends.
type PromptRoute interface {
	Send(context.Context, harness.SendRequest) (harness.SendResult, error)
	Stop(context.Context, string) (harness.ActionResult, bool, error)
}

// PiTarget owns one installed endpoint until retirement or handback.
type PiTarget struct {
	s     *sess
	token dispatchToken
	route PromptRoute
}

func (e *Engine) BindPi(ctx context.Context, id string, route PromptRoute) (*PiTarget, error) {
	if route == nil || e.cfg.Typist == nil || e.cfg.Screen == nil {
		return nil, errors.New("Pi prompt delivery unavailable")
	}
	w := typingLock(id)
	if !w.TryLock() {
		return nil, harness.ErrBusy
	}
	defer w.Unlock()
	_, release, ok := panelock.TryAcquire(ctx, id)
	if !ok {
		return nil, harness.ErrBusy
	}
	defer release()
	e.mu.Lock()
	s := e.sessions[id]
	e.mu.Unlock()
	if s == nil {
		return nil, errNotSent
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Endpoint replacement takes the session first. Recheck ownership
	// under both locks before publishing a route for this session.
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sessions[id] != s {
		return nil, errNotSent
	}
	if s.ctx.Err() != nil || s.ad == nil || s.ad.origin != "built-in" || s.ad.Adapter.Adapter != "pi" || !s.gateOK || len(s.queue) != 0 {
		return nil, harness.ErrBusy
	}
	targets.Lock()
	defer targets.Unlock()
	d := targetLocked(id)
	if d.pi != nil || d.fence != nil {
		return nil, harness.ErrBusy
	}
	targets.next++
	d.token = targets.next
	t := &PiTarget{s: s, route: route, token: dispatchToken{id: id, token: d.token, endpoint: s.ctx}}
	d.pi = t
	return t, nil
}

func (s *sess) piRoute() PromptRoute {
	targets.Lock()
	defer targets.Unlock()
	if d := targets.byID[s.id]; d != nil && d.pi != nil && d.pi.s == s {
		return d.pi.route
	}
	return nil
}

func (t *PiTarget) Current() bool { return t.s.ctx.Err() == nil && t.token.owns(t.s.id) }

// Handback closes admission immediately. A writer inside Type still
// fences this pane until it returns, even when its context has expired.
func (t *PiTarget) Handback() {
	targets.Lock()
	defer targets.Unlock()
	if d := targets.byID[t.s.id]; d != nil && d.pi == t {
		targets.next++
		d.token = targets.next
		d.pi = nil
	}
}

func (s *sess) emptyAfterHandback(ctx context.Context, selected dispatchToken) bool {
	if !s.piLine(ctx, "") {
		return false
	}
	targets.Lock()
	defer targets.Unlock()
	d := targets.byID[s.id]
	if d == nil || selected.token != d.token || d.fence != nil {
		return false
	}
	d.checkLine = false
	return true
}

func (t *PiTarget) Interrupt(ctx context.Context) (harness.ActionResult, error) {
	if !t.Current() {
		return harness.ActionResult{}, errNotSent
	}
	panelock.Stop(t.s.id)
	return t.s.e.Interrupt(ctx, t.s.id)
}

// Project is a display item only. Nothing here starts a legacy drain.
func (t *PiTarget) Project(id, text string, images []string, queued bool) harness.Item {
	s := t.s
	s.mu.Lock()
	defer s.mu.Unlock()
	it := s.newUserItemLocked(text, harness.ImageRefs(images), queued)
	it.ID = id
	if queued && t.Current() {
		s.publishLocked([]harness.Item{it}, nil)
		it, _ = s.e.log.Get(s.id, id)
	}
	return it
}

// Reconcile removes a suspended legacy projection after its queued
// effect was withdrawn during reattachment.
func (t *PiTarget) Reconcile(id string) {
	if it, ok := t.s.e.log.Get(t.s.id, id); ok {
		t.Withdraw(it)
	}
}

func (t *PiTarget) Uncertain(id, text string) {
	s := t.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if !t.Current() {
		return
	}
	if it, ok := s.e.log.Get(s.id, id); ok && it.User != nil && it.User.Queued {
		u := *it.User
		u.Queued, u.Withdrawn = false, true
		it.User = &u
		s.publishLocked([]harness.Item{it}, nil)
	}
	s.publishLocked([]harness.Item{{ID: "unsent-" + s.e.newID(), Kind: harness.KindNotice, At: s.e.cfg.Now(),
		Notice: &harness.NoticeBody{Level: "error", Code: harness.NoticeError, Reason: "refused", Text: "Pi may already have this prompt. Check the terminal before sending it again. " + clipNotice(text)}}}, nil)
}

func (t *PiTarget) Withdraw(it harness.Item) {
	s := t.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if it.User == nil || !it.User.Queued || !t.Current() {
		return
	}
	u := *it.User
	u.Queued, u.Withdrawn = false, true
	it.User = &u
	s.publishLocked([]harness.Item{it}, nil)
}

// NotSent explains a withdrawal to a legacy caller.
func (t *PiTarget) NotSent(reason, text string) {
	s := t.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.Current() {
		s.publishLocked([]harness.Item{{ID: "unsent-" + s.e.newID(), Kind: harness.KindNotice, At: s.e.cfg.Now(), Notice: &harness.NoticeBody{Level: "error", Code: harness.NoticeError, Reason: "refused", Text: reason + " " + clipNotice(text)}}}, nil)
	}
}
