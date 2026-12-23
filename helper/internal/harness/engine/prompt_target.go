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

// PromptTarget owns one installed endpoint until retirement or handback.
type PromptTarget struct {
	s     *sess
	token dispatchToken
	route PromptRoute
}

func (e *Engine) BindPi(ctx context.Context, id string, route PromptRoute) (*PromptTarget, error) {
	return e.BindPrompt(ctx, id, "pi", route)
}

// BindPrompt pins the built-in adapter as well as the physical pane.
// The session registry calls both versions of OpenCode "opencode".
func (e *Engine) BindPrompt(ctx context.Context, id, agent string, route PromptRoute) (*PromptTarget, error) {
	adapter := agent
	switch agent {
	case "pi", "claude":
	case "opencode", "opencode2":
		adapter = "opencode2"
	default:
		return nil, errNotSent
	}
	if route == nil || e.cfg.Typist == nil || e.cfg.Screen == nil {
		return nil, errors.New("prompt delivery unavailable")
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
	if s.ctx.Err() != nil || s.ad == nil || s.ad.origin != "built-in" || s.ad.Adapter.Adapter != adapter || !s.gateOK || len(s.queue) != 0 {
		return nil, harness.ErrBusy
	}
	targets.Lock()
	defer targets.Unlock()
	d := targetLocked(id)
	if d.target != nil || d.fence != nil {
		return nil, harness.ErrBusy
	}
	targets.next++
	d.token = targets.next
	t := &PromptTarget{s: s, route: route, token: dispatchToken{id: id, token: d.token, endpoint: s.ctx}}
	d.target = t
	return t, nil
}

func (s *sess) promptRoute() PromptRoute {
	targets.Lock()
	defer targets.Unlock()
	if d := targets.byID[s.id]; d != nil && d.target != nil && d.target.s == s {
		return d.target.route
	}
	return nil
}

// Ready checks the Claude transcript binding or OpenCode endpoint before attach.
func (t *PromptTarget) Ready(ctx context.Context, p PromptProcess) bool {
	if t.s.claudeCode() {
		_, _, ok := t.s.claudeSource(ctx, p)
		return ok && t.Current()
	}
	if t.s.openCode2() {
		if _, ok := t.s.openCodeSource(ctx, p); !ok {
			return false
		}
	}
	return t.Current()
}

// Editor reports only whether the agent has drawn the input line and
// whether it is occupied. The contents of a desk draft stay in the pane.
func (t *PromptTarget) Editor(ctx context.Context) (visible, occupied bool) {
	s := t.s
	if s.claudeCode() {
		body, ok := s.claudeLine(ctx)
		return ok, ok && body != ""
	}
	if !s.openCode2() {
		ed, ok := s.piEditor(ctx)
		return ok, ok && !ed.empty()
	}
	screen, err := s.e.cfg.Screen(ctx, s.id)
	home, empty, ok := openCodeEditor(screen)
	if err != nil || !ok {
		return false, false
	}
	s.mu.Lock()
	named := s.conv != ""
	s.mu.Unlock()
	// A blank editor is the right one only on the launch screen for
	// an unnamed chat and inside the conversation for a named one.
	return !empty || home != named, !empty
}

func (t *PromptTarget) Current() bool { return t.s.ctx.Err() == nil && t.token.owns(t.s.id) }

// Handback closes admission immediately. A writer inside Type still
// fences this pane until it returns, even when its context has expired.
func (t *PromptTarget) Handback() {
	targets.Lock()
	defer targets.Unlock()
	if d := targets.byID[t.s.id]; d != nil && d.target == t {
		targets.next++
		d.token = targets.next
		d.target = nil
	}
}

func (s *sess) emptyAfterHandback(ctx context.Context, selected dispatchToken) bool {
	if !s.promptEmpty(ctx) {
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

func (t *PromptTarget) Interrupt(ctx context.Context) (harness.ActionResult, error) {
	if !t.Current() {
		return harness.ActionResult{}, errNotSent
	}
	panelock.Stop(t.s.id)
	return t.s.e.Interrupt(ctx, t.s.id)
}

// Project is a display item only. Nothing here starts a legacy drain.
func (t *PromptTarget) Project(id, text string, images []string, queued bool) harness.Item {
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
func (t *PromptTarget) Reconcile(id string) {
	if it, ok := t.s.e.log.Get(t.s.id, id); ok {
		t.Withdraw(it)
	}
}

func (t *PromptTarget) Uncertain(id, text string) {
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
	s.publishLocked([]harness.Item{{ID: unsentNotice + s.e.newID(), Kind: harness.KindNotice, At: s.e.cfg.Now(),
		Notice: &harness.NoticeBody{Level: "error", Code: harness.NoticeError, Reason: "refused", Text: "The agent may already have this prompt. Check the terminal before sending it again. " + text}}}, nil)
}

func (t *PromptTarget) Withdraw(it harness.Item) {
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

// NotSent explains a withdrawal to a legacy caller. The withdrawn prompt
// itself is not shown there, so the notice keeps all of its text
// (unsentNotice).
func (t *PromptTarget) NotSent(reason, text string) {
	s := t.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.Current() {
		s.publishLocked([]harness.Item{{ID: unsentNotice + s.e.newID(), Kind: harness.KindNotice, At: s.e.cfg.Now(), Notice: &harness.NoticeBody{Level: "error", Code: harness.NoticeError, Reason: "refused", Text: reason + " " + text}}}, nil)
	}
}

// Notice tells a legacy reader something about its prompts.
func (t *PromptTarget) Notice(text string) {
	s := t.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.Current() {
		s.publishLocked([]harness.Item{{ID: unsentNotice + s.e.newID(), Kind: harness.KindNotice, At: s.e.cfg.Now(), Notice: &harness.NoticeBody{Level: "error", Code: harness.NoticeError, Reason: "refused", Text: text}}}, nil)
	}
}
