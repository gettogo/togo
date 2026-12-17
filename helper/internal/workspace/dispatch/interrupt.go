package dispatch

import (
	"context"
	"errors"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// A stopped writer, a lagging source and an unavailable send action all
// leave the version 1 interrupt available. Only accept the same process,
// conversation and generation. During restart wait briefly for discovery.
func (s *Service) stopBinding(ctx context.Context, in store.Stop) (Binding, bool) {
	b, err := s.waitForBinding(ctx, in.ConversationID, func(probe context.Context) (Binding, error) {
		s.mu.Lock()
		var prior Binding
		if x := s.lanes[in.ConversationID]; x != nil {
			prior = x.last
		}
		s.mu.Unlock()
		return s.readStop(probe, in.ConversationID, prior)
	})
	return b, err == nil && RequiresWriter(b.Agent) && b.ConversationID == in.ConversationID && b.Generation == in.Generation && b.SessionID != "" &&
		b.Incarnation.Known() && b.Availability != "ended" && b.Availability != "offline"
}

// An online conversation can wait behind long histories well after boot.
// Give discovery three seconds from the command, including probes. A live
// binding (even a different generation) or a real error ends the wait.
func (s *Service) waitForBinding(ctx context.Context, id string, read func(context.Context) (Binding, error)) (Binding, error) {
	wait, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	loader, _ := s.bind.(interface {
		prioritize(context.Context, string) bool
	})
	for {
		changed := s.roster.Changed()
		b, err := read(wait)
		if wait.Err() != nil {
			return Binding{}, wait.Err()
		}
		if !errors.Is(err, terminal.ErrUnknown) {
			return b, err
		}
		// The session mapping can arrive later than the stored conversation.
		// Retry until the request gets through, then wait for the reader.
		if loader != nil && loader.prioritize(wait, id) {
			loader = nil
		}
		select {
		case <-wait.Done():
			return Binding{}, err
		case <-s.ctx.Done():
			return Binding{}, err
		case <-changed:
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (s *Service) readStop(ctx context.Context, id string, prior Binding) (Binding, error) {
	probe, cancel := context.WithTimeout(ctx, 350*time.Millisecond)
	defer cancel()
	b, err := s.bind.Bind(probe, id)
	if !prior.Incarnation.Known() {
		return b, err
	}
	if err != nil {
		if errors.Is(err, terminal.ErrUnknown) {
			return Binding{}, err
		}
		// The store rechecks its current run in the admission transaction.
		prior.ActiveRun = ""
		prior.Complete = false
		return prior, nil
	}
	if b.SessionID == prior.SessionID && b.Generation == prior.Generation && b.ConversationID == prior.ConversationID {
		if !b.Incarnation.Known() {
			b.Incarnation = prior.Incarnation
		} else if !b.Incarnation.Same(prior.Incarnation) {
			return Binding{}, ErrUnavailable
		}
		if b.Native == "" {
			b.Native = prior.Native
		}
	}
	return b, nil
}

func (s *Service) stop(ctx context.Context, principal, id string, in store.Stop) (workspace.Receipt, error) {
	b, ok := s.stopBinding(ctx, in)
	gate := store.Admission{ConversationID: in.ConversationID, Generation: in.Generation, RunNative: b.ActiveRun, OpenRequests: b.OpenRequests}
	var interrupt *engine.PromptInterrupt
	if ok {
		interrupt = s.engine.PromptInterrupt(ctx, b.SessionID, b.Agent, b.process())
	}
	if interrupt == nil {
		gate.Refuse = "This run cannot be stopped from here yet."
	} else {
		gate.LiveStop = true
	}
	r, w, err := s.db.Admit(ctx, principal, id, in, gate)
	if err != nil || w.EffectID == "" {
		return r, err
	}
	result, err := s.db.Claim(ctx, store.ClaimRequest{EffectID: w.EffectID, Correlation: id, Mark: store.Mark{Feed: store.TerminalFeed, Identity: b.Generation}, LiveStop: true})
	if err != nil || !result.Claimed {
		return r, err
	}
	valid := func() bool {
		next, err := s.readStop(ctx, in.ConversationID, b)
		return err == nil && next.SessionID == b.SessionID && next.Generation == b.Generation &&
			next.ConversationID == b.ConversationID && next.Incarnation.Same(b.Incarnation) && next.Agent == b.Agent &&
			next.Availability != "ended" && next.Availability != "offline" &&
			(next.Native == b.Native || b.Native == "") &&
			(store.RunStands(w.RunNative, next.ActiveRun, next.OpenRequests) || next.ActiveRun == "" && !next.Complete)
	}
	attempted, err := interrupt.InterruptRun(ctx, valid)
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
		return r, err
	}
	return r, nil
}
