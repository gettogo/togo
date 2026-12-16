package dispatch

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// Run drains only this target. Other lanes and Stop never wait on it.
func (l *Lane) Run(ctx context.Context) error {
	defer l.Handback()
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	for l.current() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
		l.mu.Lock()
		pending := len(l.items) > 0
		l.mu.Unlock()
		if !pending {
			continue
		}
		if err := l.Step(ctx); err != nil && !errors.Is(err, harness.ErrBusy) && !errors.Is(err, source.ErrNoEnd) {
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
	if l.uncertain.Load() {
		return none, ErrUncertain
	}
	if !l.writing.TryLock() {
		return none, harness.ErrBusy
	}
	defer l.writing.Unlock()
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
// entries while this reader proves a physical byte range.
const proofFeed = "pi-prompt"

func (l *Lane) write(ctx context.Context, b Binding, p *projection, w store.Work) (harness.SendResult, error) {
	process := b.process()
	valid := func() bool {
		next, ok := l.binding(ctx)
		return ok && next.idle() && next.process() == process && !p.stopped.Load() && (w.Mode == "now" || next.Actions["queue"].Available)
	}
	correlation := fmt.Sprintf("%x", sha256.Sum256([]byte(w.Text)))
	claimed := false
	claim := func(a source.PiAnchor) error {
		result, err := l.ledger.Claim(ctx, store.ClaimRequest{EffectID: w.EffectID, Mark: store.Mark{Feed: proofFeed, Identity: a.Identity, Position: a.Size}, Correlation: correlation})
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
	out, err := l.target.Write(ctx, process, p.item.ID, w.Text, claim, valid)
	if !claimed {
		return out.Result, err
	}
	// A dropped RPC cannot leave a reusable claim after a possible write.
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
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
	defer l.forget(p.item.ID)
	proven := false
	defer func() {
		if !proven {
			l.uncertain.Store(true)
			l.target.Uncertain(p.item.ID, w.Text)
		}
	}()
	if !out.Released {
		return out.Result, ErrUncertain
	}
	// The pane is released before any wait for Pi's first assistant record.
	deadline := time.Now().Add(2 * time.Second)
	for l.current() && finish.Err() == nil {
		got, readErr := l.target.Intake(finish, process, out.Anchor, w.Text)
		if readErr == nil {
			next, ok := l.binding(finish)
			if !ok || next.Native != "" && next.Native != got.Native {
				break
			}
			if err := l.record(finish, w, out.Anchor, got, correlation); err != nil {
				if !errors.Is(err, store.ErrStaleReading) {
					l.Handback()
				}
				break
			}
			r, err := l.ledger.ReadReceipt(finish, w.CommandID)
			if err != nil {
				l.Handback()
				break
			}
			if r.State == "applied" {
				proven = true
				l.mu.Lock()
				l.native = got.Native
				l.mu.Unlock()
				return out.Result, nil
			}
			break
		}
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-finish.Done():
		case <-time.After(60 * time.Millisecond):
		}
	}
	if l.current() {
		if err := l.ledger.RecordDispatch(finish, w.EffectID, store.Ambiguous); err != nil {
			l.Handback()
		}
	}
	return out.Result, ErrUncertain
}

func (l *Lane) record(ctx context.Context, w store.Work, a source.PiAnchor, got source.PiIntake, correlation string) error {
	cursor, err := l.ledger.ProofPosition(ctx, w.ConversationID, proofFeed)
	if err != nil {
		return err
	}
	r := store.Reading{ConversationID: w.ConversationID, Feed: proofFeed, Identity: a.Identity, To: got.Position,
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
