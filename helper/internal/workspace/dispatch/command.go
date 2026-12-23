package dispatch

import (
	"context"
	"errors"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

const (
	notReady     = "Messages cannot be sent from here yet."
	notSupported = "This action is not available in the workspace yet."
	busy         = "The agent is busy. Wait for it to finish or queue the prompt."
)

// Command returns the first committed receipt. Further transitions belong
// to the event stream. Replaying a command never schedules a second write.
func (s *Service) Command(ctx context.Context, principal, id string, in store.Intent) (workspace.Receipt, error) {
	gate := store.Admission{}
	switch v := in.(type) {
	case store.DraftPut, store.Advance, store.SetMark:
		return s.db.Accept(ctx, principal, id, in)
	case store.Send:
		return s.prompt(ctx, principal, id, in, v.ConversationID, v.Generation, v.Mode)
	case store.Resolve:
		if v.Decision == "arrived" {
			r, err := s.db.Accept(ctx, principal, id, in)
			if err == nil && r.State == "applied" {
				if l := s.lookup(v.ConversationID); l != nil {
					l.signal()
				}
			}
			return r, err
		}
		return s.prompt(ctx, principal, id, in, v.ConversationID, v.Generation, "")
	case store.Stop:
		return s.stop(ctx, principal, id, v)
	case store.Answer:
		return s.answer(ctx, principal, id, v)
	default:
		gate.Refuse = notSupported
	}
	r, _, err := s.db.Admit(ctx, principal, id, in, gate)
	return r, err
}

func checkText(text string, attachments []string) string {
	if len(attachments) > 0 {
		return "The workspace accepts text only here. Remove the attachments first."
	}
	if !engine.PromptInput(text) {
		return "Enter a prompt without control characters."
	}
	return ""
}

func (s *Service) prompt(ctx context.Context, principal, id string, in store.Intent, conversation, generation, mode string) (workspace.Receipt, error) {
	gate := store.Admission{ConversationID: conversation, Generation: generation}
	var admitted *Binding
	came := time.Now()
	var gated time.Duration
	l := s.ready(ctx, conversation, generation)
	if l == nil || l.initial.Generation != generation {
		gate.Refuse = notReady
	} else if mode == "now" && !l.admit.TryLock() {
		gate.Refuse = busy
	} else {
		if mode != "now" {
			l.admit.Lock()
		}
		defer l.admit.Unlock()
		// Waiting for the lock can outlast the caller. A ledger call with
		// its ended context would read as a storage fault and retire the lane.
		if err := ctx.Err(); err != nil {
			return workspace.Receipt{}, err
		}
		b, ok := l.admissionBinding(ctx, mode)
		refuse := false
		if mode == "now" {
			gate := time.Now()
			b, ok, refuse = l.settle(ctx, b, ok)
			gated = time.Since(gate)
		}
		if err := ctx.Err(); err != nil {
			return workspace.Receipt{}, err
		}
		admitted = &b
		l.mu.Lock()
		n := len(l.items)
		l.mu.Unlock()
		var block string
		if ok && mode == "now" && n == 0 && !refuse && b.idle() {
			block = l.editorBlock(ctx)
		}
		switch {
		case !ok && !refuse:
			gate.Refuse = notReady
		case mode != "" && l.held(ctx):
			gate.Refuse = l.heldBack(ctx).Error()
		case block != "":
			gate.Refuse = block
		case n >= engine.MaxQueued:
			gate.Refuse = "The prompt queue is full."
		default:
			if send, yes := in.(store.Send); yes && mode == "queue" {
				send.QueueOwner = b.owner(l.queueToken, true)
				in = send
			}
			gate.CheckPrompt = func(m, text string, attachments []string) string {
				if m == "now" && (n > 0 || refuse || !b.idle()) {
					return busy
				}
				if m == "queue" && !b.Actions["queue"].Available {
					return "The agent cannot queue this prompt."
				}
				return checkText(text, attachments)
			}
		}
	}
	r, w, err := s.db.Admit(ctx, principal, id, in, gate)
	if err != nil {
		if l != nil && !errors.Is(err, store.ErrCommandReused) {
			l.storageFailure(err)
		}
		return r, err
	}
	if w.EffectID == "" {
		if l != nil && mode == "now" && r.State == "refused" {
			l.recheckEditor()
		}
		return r, nil
	}
	now := w.Mode == "now"
	p := &projection{item: l.target.Project(r.MessageID, w.Text, nil, !now), effect: w.EffectID, command: id, admitted: came, gated: gated, seen: admitted, ownPrompt: l.ownPrompt(*admitted)}
	l.mu.Lock()
	l.items[r.MessageID] = p
	l.mu.Unlock()
	s.write(l, p, now)
	return r, nil
}

// Pi creates its file on the first turn. Proof can name that file
// before the mapper has opened it. During this gap the launch mark
// correctly fails. In a named chat, a queue projection can also
// overlap the next source sample. Wait only before admission and
// only on the same target. No command has been stored or dispatched.
func (l *Lane) admissionBinding(ctx context.Context, mode string) (Binding, bool) {
	b, ok := l.binding(ctx)
	launch := l.initial.Identity == "launch" && b.Identity == "launch"
	queue := mode == "queue" && b.Identity == "agent" && b.Native != ""
	if ok || mode == "" || !b.Passing || (!launch && !queue) {
		return b, ok
	}
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for !ok && b.Passing && b.Availability == "online" && l.initial.sameProcess(b) && l.current() {
		l.mu.Lock()
		native, pending := l.native, len(l.items)
		l.mu.Unlock()
		// The receipt can become visible just before the reader sets
		// l.native. Only positive evidence of a different name is final.
		if native == "" && pending == 0 || native != "" && b.Native != "" && b.Native != native {
			return b, false
		}
		// A partial read of a named turn can show the user entry
		// without its already-written stop. Let a complete binding
		// decide busy in CheckPrompt. Never wait out a known busy turn.
		if mode == "now" && (b.Identity == "launch" && b.ActiveRun != "" || len(b.OpenRequests) > 0 || b.Unsure) {
			return b, false
		}
		select {
		case <-wait.Done():
			return b, false
		case <-l.closed:
			return b, false
		case <-time.After(100 * time.Millisecond):
		}
		b, ok = l.binding(wait)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return b, ok && b.Identity == "agent" && b.Native != "" && b.Native == l.native
}
