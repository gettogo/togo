package dispatch

import (
	"context"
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

const (
	noEditor   = "The terminal input is not ready yet."
	unsentText = "There is unsent text in the terminal. Clear it or send it there first."
)

func (l *Lane) editorBlock(ctx context.Context) string {
	visible, occupied := l.target.Editor(ctx)
	switch {
	case !visible:
		return noEditor
	case occupied:
		return unsentText
	default:
		return ""
	}
}

const laneSafety = 15 * time.Second

// A signal means "read current state". Leave at most one pending, including
// when a change arrives during a probe or while a prompt is being written.
func (l *Lane) signal() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

func (l *Lane) recheckEditor() {
	l.recheck.Store(true)
	l.signal()
}

func (l *Lane) wait(ctx context.Context, delay time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-l.closed:
		return ErrUnavailable
	case <-l.wake:
	case <-time.After(delay):
	}
	return nil
}

func (l *Lane) writerState(reason string) *Writer {
	return &Writer{OnBusyChange: l.recheckEditor, SendBlock: reason, WaitingForEditor: reason == noEditor}
}

// editorWatch is reset when nobody is looking or a turn is running.
// The next viewer or return to idle requests a fresh sample.
type editorWatch struct {
	next  time.Time
	delay time.Duration
}

func (w *editorWatch) needed(busy bool, viewers int32, pending bool) bool {
	if busy || (viewers == 0 && !pending) {
		*w = editorWatch{}
		return false
	}
	return true
}

func (w *editorWatch) sampled(now time.Time, block string, changed bool) {
	if changed {
		w.delay = 0
	}
	limit := 30 * time.Second
	if block != "" {
		limit = 5 * time.Second
	}
	w.delay = min(limit, max(600*time.Millisecond, 2*w.delay))
	w.next = now.Add(w.delay)
}

// run drains only this target. Other lanes and Stop never wait on it.
func (l *Lane) run(ctx context.Context, s *Service, row Ready) error {
	defer l.Handback()
	w := l.writerState(l.atAttach)
	release := s.roster.Writer(row, w)
	defer func() { release() }()
	var watch editorWatch
	delay := laneSafety
	l.signal() // Recovered work and viewers already present at attachment.
	for l.current() {
		if err := l.wait(ctx, delay); err != nil {
			return err
		}
		if !l.current() || ctx.Err() != nil {
			return ErrUnavailable
		}
		delay = laneSafety
		l.mu.Lock()
		pending := false
		for _, p := range l.items {
			if p.item.User != nil && p.item.User.Queued {
				pending = true
				break
			}
		}
		l.mu.Unlock()
		// A desk draft changes without a chat event. Only an idle editor
		// with a viewer or waiting work needs sampling. Look again on
		// reconnect, after a turn and after a send failed at the pane.
		if !watch.needed(w.Busy(), s.viewers.Load(), pending) {
			continue
		}
		if l.recheck.Swap(false) {
			watch = editorWatch{}
		}
		if !time.Now().Before(watch.next) {
			if !l.writing.TryLock() {
				delay = 300 * time.Millisecond
				continue
			}
			reason := l.editorBlock(ctx)
			l.writing.Unlock()
			watch.sampled(time.Now(), reason, reason != w.SendBlock)
			if reason != w.SendBlock {
				old := release
				w = l.writerState(reason)
				release = s.roster.Writer(row, w)
				old()
			}
		}
		delay = min(delay, time.Until(watch.next))
		if !pending || w.SendBlock != "" {
			continue
		}
		switch err := l.Step(ctx); {
		case err == nil, errors.Is(err, ErrUncertain):
			// Proof or a manual decision releases the next prompt.
		case errors.Is(err, harness.ErrBusy), errors.Is(err, source.ErrNoEnd), errors.Is(err, errEditor), errors.Is(err, errNotRead):
			// The binding or pane may lag the terminal's idle hint.
			delay = min(delay, time.Second)
		default:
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
	if requested != nil && requested.item.User != nil && requested.item.User.Queued {
		// Both send APIs try a new prompt first. A held one needs the drain.
		defer l.signal()
	}
	if !l.current() {
		return none, fmt.Errorf("%w: the lane was handed back", harness.ErrBusy)
	}
	if !l.writing.TryLock() {
		return none, fmt.Errorf("%w: the writer is held", harness.ErrBusy)
	}
	defer l.writing.Unlock()
	if l.held(ctx) {
		return none, l.heldBack(ctx)
	}
	b, ok := l.binding(ctx)
	if atWork(b) {
		return none, errAtWork
	}
	if !ok || !b.idle() {
		return none, fmt.Errorf("%w: binding not ready (%s)", harness.ErrBusy, b.Reason)
	}
	heads, err := l.ledger.Select(ctx, math.MaxInt)
	if err != nil {
		l.storageFailure(err)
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
			return none, fmt.Errorf("%w: the send was taken back", harness.ErrBusy)
		}
		if w.Mode == "now" && moved(p, b) {
			return none, errMoved
		}
		if err := l.settled(ctx, p, w.Text); err != nil {
			return none, err
		}
		if requested != nil && l.target.Leftover(ctx) {
			return none, l.refuse(ctx, p, w.Text, engine.LeftoverText, errEditor)
		}
		return l.write(ctx, b, p, w)
	}
	return none, fmt.Errorf("%w: the send is no longer queued here", harness.ErrBusy)
}

// Evidence has its own cursor. The terminal projection counts mapped
// entries while the reader proves a byte range or a message after a cursor.
// A feed belongs to a process generation. Reusing it after a relaunch
// would route the new proof to the retired agent's conversation.
func (l *Lane) proofFeed() string {
	if l.initial.Agent == "pi" || l.initial.Agent == "claude" {
		return l.initial.Agent + "-prompt/" + l.initial.Generation
	}
	return "opencode2-prompt/" + l.initial.Generation
}

func (l *Lane) write(ctx context.Context, b Binding, p *projection, w store.Work) (harness.SendResult, error) {
	process := b.process()
	ran := false
	valid := func() bool {
		next, ok := l.binding(ctx)
		ran = ran || next.ActiveRun != ""
		// A "now" send holds only while no turn or question came and went
		// since it was admitted, up to the claim and before every key.
		return ok && next.idle() && next.process() == process && !p.stopped.Load() && (w.Mode == "now" || next.Actions["queue"].Available) &&
			(w.Mode != "now" || !moved(p, next))
	}
	correlation := store.PromptCorrelation(l.target.RecordedText(w.Text))
	terminal := len(p.images) > 0 || !engine.PromptText(w.Text)
	claimed := false
	claim := func(a source.PromptAnchor) error {
		proof, err := (reader{PID: process.PID, Started: process.Started, Birth: process.Birth, Anchor: a}).encode()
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
			l.storageFailure(err)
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
		p.claimed.Store(true)
		return nil
	}
	text := w.Text
	if terminal {
		text = p.item.User.Text
	}
	out, err := l.target.Write(ctx, process, p.item.ID, text, p.images, claim, valid)
	if out.Attempted && !terminal {
		// b is the look the write began on. valid kept it current up to
		// Enter for a "now" send; a queued one may have seen more counted
		// since, and then its entry is let go at the next look.
		l.mu.Lock()
		l.own = ownEntry{prompt: p.item.ID, conv: b.ConversationID, gen: b.Generation, events: b.Events}
		l.mu.Unlock()
	}
	if !claimed {
		if errors.Is(err, source.ErrNoEnd) && l.current() {
			if !valid() {
				return out.Result, harness.ErrBusy
			}
			if ok, _, cancelErr := l.withdrawAs(context.WithoutCancel(ctx), p, store.RecordMissing); cancelErr != nil {
				return out.Result, cancelErr
			} else if ok {
				l.target.NotSent(store.RecordMissing, w.Text)
			}
		}
		return out.Result, err
	}
	// A dropped RPC cannot leave a reusable claim after a possible write.
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if !out.Attempted && (out.Staged || !terminal && !l.current()) {
		working := out.Working || ran
		if out.Staged {
			r := reader{Anchor: out.Anchor, PID: process.PID, Started: process.Started, Birth: process.Birth, work: w, itemID: p.item.ID, correlation: correlation}
			// Someone at the desk may have pressed Enter on it, unless it
			// is still there or never was. The agent's record outranks both.
			if out.Draft == engine.DraftUnknown || working && out.Draft == engine.DraftNeverShown || !terminal && l.recorded(finish, r) {
				return l.maybeEntered(finish, p, r, terminal, out.Result)
			}
		}
		outcome, reason := store.EditorFailed, store.EditorFailure
		if working && out.Staged {
			outcome, reason = store.WorkingLeft, store.WorkingTextLeft
		}
		if saveErr := l.ledger.RecordDispatch(finish, w.EffectID, outcome); saveErr != nil {
			l.storageFailure(saveErr)
			return out.Result, saveErr
		}
		l.forget(p.item.ID)
		l.target.Withdraw(p.item)
		l.target.NotSent(reason, w.Text)
		return out.Result, &refusal{reason, errEditor}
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
	if outcome == store.Ambiguous {
		l.unproven(reader{Anchor: out.Anchor, PID: process.PID, Started: process.Started, Birth: process.Birth, work: w, itemID: p.item.ID, correlation: correlation})
	}
	if saveErr := l.ledger.RecordDispatch(finish, w.EffectID, outcome); saveErr != nil {
		l.storageFailure(saveErr)
		return out.Result, ErrUncertain
	}
	if !out.Attempted {
		if w.Mode == "now" {
			l.forget(p.item.ID)
		} else if p.stopped.Load() {
			if _, _, err := l.withdraw(finish, p); err != nil {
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
		return out.Result, ErrUncertain
	}
	return out.Result, l.watch(reader{Anchor: out.Anchor, PID: process.PID, Started: process.Started, Birth: process.Birth, work: w, itemID: p.item.ID, correlation: correlation})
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
