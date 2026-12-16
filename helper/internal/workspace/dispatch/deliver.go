package dispatch

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

var errEditor = errors.New(store.EditorFailure)

// Run drains only this target. Other lanes and Stop never wait on it.
func (l *Lane) Run(ctx context.Context) error {
	defer l.Handback()
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	for l.current() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-l.closed:
			return ErrUnavailable
		case <-tick.C:
		}
		l.mu.Lock()
		pending := false
		for _, p := range l.items {
			if p.item.User != nil && p.item.User.Queued {
				pending = true
				break
			}
		}
		l.mu.Unlock()
		if !pending {
			continue
		}
		if err := l.Step(ctx); err != nil && !errors.Is(err, harness.ErrBusy) && !errors.Is(err, source.ErrNoEnd) && !errors.Is(err, ErrUncertain) && !errors.Is(err, errEditor) {
			return err
		}
	}
	return ErrUnavailable
}

// Step attempts at most one queued prompt. A now send belongs only to
// the call that admitted it, never to a delayed drain.
func (l *Lane) Step(ctx context.Context) error {
	_, err := l.deliver(ctx, nil)
	return err
}

func (l *Lane) deliver(ctx context.Context, requested *projection) (harness.SendResult, error) {
	var none harness.SendResult
	if !l.current() {
		return none, harness.ErrBusy
	}
	if !l.writing.TryLock() {
		return none, harness.ErrBusy
	}
	defer l.writing.Unlock()
	if l.held(ctx) {
		return none, ErrUncertain
	}
	b, ok := l.binding(ctx)
	if !ok || !b.idle() {
		return none, harness.ErrBusy
	}
	heads, err := l.ledger.Select(ctx, math.MaxInt)
	if err != nil {
		l.Handback()
		return none, err
	}
	for _, w := range heads {
		if w.ConversationID != b.ConversationID || w.Generation != b.Generation || w.Kind != "prompt" {
			continue
		}
		if requested != nil && requested.effect != w.EffectID || requested == nil && w.Mode != "queue" {
			continue
		}
		if w.Mode == "queue" && !b.Actions["queue"].Available {
			return none, harness.ErrBusy
		}
		l.mu.Lock()
		var p *projection
		for _, it := range l.items {
			if it.effect == w.EffectID {
				p = it
				break
			}
		}
		l.mu.Unlock()
		if p == nil || p.stopped.Load() {
			return none, harness.ErrBusy
		}
		return l.write(ctx, b, p, w)
	}
	return none, harness.ErrBusy
}

// Evidence has its own cursor. The terminal projection counts mapped
// entries while the reader proves a byte range or a message after a cursor.
// A feed belongs to a process generation. Reusing it after a relaunch
// would route the new proof to the retired agent's conversation.
func (l *Lane) proofFeed() string {
	if l.initial.Agent == "pi" {
		return "pi-prompt/" + l.initial.Generation
	}
	return "opencode2-prompt/" + l.initial.Generation
}

func (l *Lane) write(ctx context.Context, b Binding, p *projection, w store.Work) (harness.SendResult, error) {
	process := b.process()
	valid := func() bool {
		next, ok := l.binding(ctx)
		return ok && next.idle() && next.process() == process && !p.stopped.Load() && (w.Mode == "now" || next.Actions["queue"].Available)
	}
	correlation := fmt.Sprintf("%x", sha256.Sum256([]byte(w.Text)))
	terminal := len(p.images) > 0 || !engine.PromptText(w.Text)
	claimed := false
	claim := func(a source.PromptAnchor) error {
		proof, err := (reader{PID: process.PID, Started: process.Started, Anchor: a}).encode()
		if err != nil {
			return err
		}
		mark := store.Mark{Feed: l.proofFeed(), Identity: a.Identity, Position: a.Size}
		if terminal {
			proof = ""
			mark = store.Mark{Feed: store.TerminalFeed, Identity: b.Generation}
		}
		result, err := l.ledger.Claim(ctx, store.ClaimRequest{Proof: proof, EffectID: w.EffectID, Mark: mark, Correlation: correlation})
		if err != nil {
			l.Handback()
			return err
		}
		if !result.Claimed {
			if result.Withdrawn {
				l.target.Withdraw(p.item)
				l.forget(p.item.ID)
			}
			return harness.ErrBusy
		}
		claimed = true
		return nil
	}
	text := w.Text
	if terminal {
		text = p.item.User.Text
	}
	out, err := l.target.Write(ctx, process, p.item.ID, text, p.images, claim, valid)
	if !claimed {
		if errors.Is(err, source.ErrNoEnd) && l.current() {
			if !valid() {
				return out.Result, harness.ErrBusy
			}
			if ok, cancelErr := l.withdraw(context.WithoutCancel(ctx), p); cancelErr != nil {
				return out.Result, cancelErr
			} else if ok {
				l.target.NotSent("The chat record was unavailable. Nothing was sent.", w.Text)
			}
		}
		return out.Result, err
	}
	// A dropped RPC cannot leave a reusable claim after a possible write.
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if !terminal && !out.Attempted && (out.Staged || !l.current()) {
		if saveErr := l.ledger.RecordDispatch(finish, w.EffectID, store.EditorFailed); saveErr != nil {
			l.Handback()
			return out.Result, saveErr
		}
		l.forget(p.item.ID)
		l.target.Withdraw(p.item)
		l.target.NotSent(errEditor.Error(), w.Text)
		return out.Result, errEditor
	}
	if !l.current() {
		return out.Result, ErrUncertain
	}
	outcome := store.NotSent
	if out.Attempted {
		outcome = store.Ambiguous
	}
	if out.Released {
		outcome = store.Sent
	}
	if terminal && out.Attempted {
		outcome = store.TerminalFailed
		if out.Released {
			outcome = store.TerminalSent
		}
	}
	if saveErr := l.ledger.RecordDispatch(finish, w.EffectID, outcome); saveErr != nil {
		l.Handback()
		return out.Result, ErrUncertain
	}
	if !out.Attempted {
		if w.Mode == "now" {
			l.forget(p.item.ID)
		} else if p.stopped.Load() {
			if _, err := l.withdraw(finish, p); err != nil {
				return out.Result, err
			}
		}
		return out.Result, harness.ErrBusy
	}
	if terminal {
		l.forget(p.item.ID)
		if !out.Released {
			l.target.Withdraw(p.item)
		}
		return out.Result, err
	}
	if !out.Released {
		l.unproven(w.CommandID, p.item.ID, w.Text)
		return out.Result, ErrUncertain
	}
	return out.Result, l.watch(reader{Anchor: out.Anchor, PID: process.PID, Started: process.Started, work: w, itemID: p.item.ID, correlation: correlation})
}

func (l *Lane) record(ctx context.Context, w store.Work, a source.PromptAnchor, got source.PromptIntake, correlation string) error {
	cursor, err := l.ledger.ProofPosition(ctx, w.ConversationID, l.proofFeed())
	if err != nil {
		return err
	}
	r := store.Reading{ConversationID: w.ConversationID, Feed: l.proofFeed(), Identity: a.Identity, To: got.Position,
		Evidence: []store.Evidence{{Position: got.Position, MessageKey: got.ID, Correlation: correlation}}}
	if cursor.Identity == a.Identity {
		r.From = cursor.Position
	} else {
		r.Replaces = cursor.Identity
	}
	if r.From > a.Size || !l.current() {
		return store.ErrStaleReading
	}
	return l.ledger.RecordReading(ctx, r)
}
