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
	busy         = "Pi is busy. Wait for it to finish or queue the prompt."
)

// Command returns the first committed receipt. Further transitions belong
// to the event stream. Replaying a command never schedules a second write.
func (s *Service) Command(ctx context.Context, principal, id string, in store.Intent) (workspace.Receipt, error) {
	gate := store.Admission{}
	switch v := in.(type) {
	case store.DraftPut, store.Advance:
		return s.db.Accept(ctx, principal, id, in)
	case store.Send:
		return s.prompt(ctx, principal, id, in, v.ConversationID, v.Generation, v.Mode)
	case store.Resolve:
		if v.Decision == "arrived" {
			return s.db.Accept(ctx, principal, id, in)
		}
		return s.prompt(ctx, principal, id, in, v.ConversationID, v.Generation, "")
	case store.Stop:
		if l := s.ready(ctx, v.ConversationID, v.Generation); l != nil && l.initial.Generation == v.Generation {
			return s.stop(ctx, l, principal, id, v)
		}
		gate = store.Admission{ConversationID: v.ConversationID, Generation: v.Generation, Refuse: notReady}
	default:
		gate.Refuse = notSupported
	}
	r, _, err := s.db.Admit(ctx, principal, id, in, gate)
	return r, err
}

func checkText(text string, attachments []string) string {
	if len(attachments) > 0 {
		return "Pi accepts text only here. Remove the attachments first."
	}
	if !engine.PiInput(text) {
		return "Enter a prompt without control characters."
	}
	return ""
}

func (s *Service) prompt(ctx context.Context, principal, id string, in store.Intent, conversation, generation, mode string) (workspace.Receipt, error) {
	gate := store.Admission{ConversationID: conversation, Generation: generation}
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
		b, ok := l.binding(ctx)
		l.mu.Lock()
		n := len(l.items)
		l.mu.Unlock()
		switch {
		case !ok:
			gate.Refuse = notReady
		case mode != "" && l.held(ctx):
			gate.Refuse = ErrUncertain.Error()
		case n >= engine.MaxQueued:
			gate.Refuse = "The prompt queue is full."
		default:
			if send, yes := in.(store.Send); yes && mode == "queue" {
				send.QueueOwner = b.owner(true)
				in = send
			}
			gate.CheckPrompt = func(m, text string, attachments []string) string {
				if m == "now" && (n > 0 || !b.idle()) {
					return busy
				}
				if m == "queue" && !b.Actions["queue"].Available {
					return "Pi cannot queue this prompt."
				}
				return checkText(text, attachments)
			}
		}
	}
	r, w, err := s.db.Admit(ctx, principal, id, in, gate)
	if err != nil {
		if l != nil && !errors.Is(err, store.ErrCommandReused) {
			l.Handback()
		}
		return r, err
	}
	if w.EffectID == "" {
		return r, nil
	}
	now := w.Mode == "now"
	p := &projection{item: l.target.Project(r.MessageID, w.Text, nil, !now), effect: w.EffectID}
	l.mu.Lock()
	l.items[r.MessageID] = p
	l.mu.Unlock()
	s.write(l, p, now)
	return r, nil
}

func (s *Service) stop(ctx context.Context, l *Lane, principal, id string, in store.Stop) (workspace.Receipt, error) {
	gate := store.Admission{ConversationID: in.ConversationID, Generation: in.Generation}
	b, ok := l.binding(ctx)
	if !ok || !b.Actions["stop"].Available {
		gate.Refuse = "This run cannot be stopped from here yet."
	}
	gate.RunNative = b.ActiveRun
	r, w, err := s.db.Admit(ctx, principal, id, in, gate)
	if err != nil || w.EffectID == "" {
		if err != nil && !errors.Is(err, store.ErrCommandReused) {
			l.Handback()
		}
		return r, err
	}
	result, err := s.db.Claim(ctx, store.ClaimRequest{EffectID: w.EffectID, Correlation: id, Mark: store.Mark{Feed: store.TerminalFeed, Identity: b.Generation}})
	if err != nil {
		l.Handback()
		return r, err
	}
	if !result.Claimed {
		return r, nil
	}
	valid := func() bool {
		next, ok := l.binding(ctx)
		return ok && next.ActiveRun == b.ActiveRun && next.Actions["stop"].Available && next.process() == b.process()
	}
	attempted, err := l.target.InterruptRun(ctx, b.process(), valid)
	outcome := store.NotSent
	if attempted {
		outcome = store.Sent
		if err != nil {
			outcome = store.Ambiguous
		}
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := s.db.RecordDispatch(finish, w.EffectID, outcome); err != nil {
		l.Handback()
	}
	return r, nil
}
