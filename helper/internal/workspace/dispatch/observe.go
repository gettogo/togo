package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// A saved reader cannot invoke the typist. FileKey, not the launch
// path, identifies a file Pi had yet to create at claim time.
type reader struct {
	Anchor              source.PromptAnchor
	PID                 int
	Started             time.Time
	Birth               string `json:",omitempty"`
	work                store.Work
	itemID, correlation string
}

// process is the agent's process the reader was made for; a reader an
// earlier helper kept names it by its start time alone.
func (r reader) process() terminal.Incarnation {
	return terminal.Incarnation{PID: r.PID, Started: r.Started, Birth: r.Birth}
}

// promptProcess is the process the reader reads for, once b was found to
// be it. A reader an earlier helper kept has no birth; it takes the one of
// b, so the process stays live when the clock is set, while its start, and
// with it the identity of the mark, stays as the reader kept it.
func (r reader) promptProcess(b Binding) engine.PromptProcess {
	birth := r.Birth
	if birth == "" {
		birth = b.Incarnation.Birth
	}
	return engine.PromptProcess{PID: r.PID, Started: r.Started, Birth: birth, Native: r.Anchor.Conversation, LaunchFile: b.LaunchFile}
}

func (r reader) encode() (string, error) {
	b, err := json.Marshal(r)
	return string(b), err
}

func (l *Lane) resume(p store.PendingPrompt) error {
	r := l.readerOf(p)
	if !p.Released || r == nil {
		return harness.ErrBusy
	}
	l.writing.Lock()
	defer l.writing.Unlock()
	l.watch(*r)
	return nil
}

// readerOf restores the reader kept with a claim, or nil.
func (l *Lane) readerOf(p store.PendingPrompt) *reader {
	var r reader
	if json.Unmarshal([]byte(p.Proof), &r) != nil || r.Anchor.Identity == "" {
		return nil
	}
	r.work = store.Work{EffectID: p.EffectID, CommandID: p.CommandID, Generation: p.Generation, ConversationID: l.initial.ConversationID, Text: p.Text}
	r.itemID, r.correlation = p.MessageID, p.Correlation
	return &r
}

// Look once before returning a receipt. If the agent is still working, continue
// independently of the RPC and of the terminal writer. The reader never
// expires solely because the model took a long time to answer.
func (l *Lane) watch(r reader) error {
	pending, err := l.observe(r)
	if !pending {
		l.signal()
		return err
	}
	l.follow(r)
	return err
}

// follow keeps looking for a prompt's record.
func (l *Lane) follow(r reader) {
	l.readers.Add(1)
	go func() {
		defer l.readers.Add(-1)
		delay := 100 * time.Millisecond
		for l.enabled.Load() {
			select {
			case <-l.closed:
				return
			case <-l.look:
			case <-time.After(delay):
			}
			// Applying the receipt opens the queue in SQLite before
			// the lane adopts the first conversation ID. Keep those
			// two steps together without taking the pane lease.
			l.writing.Lock()
			more, _ := l.observe(r)
			l.writing.Unlock()
			if !more {
				l.signal()
				return
			}
			delay = min(2*delay, time.Second)
			l.mu.Lock()
			if l.uncertain == r.work.CommandID {
				delay = 3 * time.Second
			}
			l.mu.Unlock()
		}
	}()
}

// Only positive evidence can retire a reader. A lagging mapper, a failed
// pane read and a temporarily unknown process are not identity changes.
func (l *Lane) inspect(ctx context.Context, r reader) (b Binding, changed, ready bool) {
	b, err := l.bind.Bind(ctx, l.initial.ConversationID)
	if err != nil {
		return Binding{}, false, false
	}
	i := b.Incarnation
	changed = b.Availability == "ended" || b.SessionID != "" && b.SessionID != l.initial.SessionID ||
		b.ConversationID != "" && b.ConversationID != r.work.ConversationID ||
		b.Generation != "" && b.Generation != r.work.Generation ||
		i.PID > 0 && i.PID != r.PID || i.Known() && !i.Same(r.process()) ||
		b.Native != "" && r.Anchor.Conversation != "" && b.Native != r.Anchor.Conversation
	ready = !changed && b.Availability == "online" && b.Generation == r.work.Generation && b.SessionID == l.initial.SessionID &&
		b.ConversationID == r.work.ConversationID && i.Same(r.process())
	return b, changed, ready
}

func (l *Lane) observe(r reader) (bool, error) {
	if !l.enabled.Load() {
		return false, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	prior, err := l.ledger.ReadReceipt(ctx, r.work.CommandID)
	if err != nil {
		return true, nil
	}
	if prior.State == "uncertain" {
		if retired, err := l.ledger.PromptRetired(ctx, r.work.CommandID); err != nil || retired {
			return err != nil, nil // a new prompt may have the same words
		}
	}
	if prior.State == "applied" || prior.Resolution != "" || prior.State == "withdrawn" {
		// A deliberate retry shares the message id, not the effect.
		l.mu.Lock()
		if p := l.items[r.itemID]; p != nil && p.effect == r.work.EffectID {
			delete(l.items, r.itemID)
		}
		l.mu.Unlock()
		return false, nil
	}
	b, changed, ready := l.inspect(ctx, r)
	if changed || !l.target.Current() {
		return l.doubt(ctx, r, false)
	}
	if !ready {
		return true, nil
	}
	got, err := l.target.Intake(ctx, r.promptProcess(b), r.Anchor, r.work.Text)
	if errors.Is(err, source.ErrPromptPending) || errors.Is(err, context.DeadlineExceeded) {
		return true, nil
	}
	after, changed, ready := l.inspect(ctx, r)
	if changed {
		return l.doubt(ctx, r, false)
	}
	if !ready {
		return true, nil
	}
	if err != nil {
		return l.doubt(ctx, r, true)
	}
	if after.Native != "" && after.Native != got.Native {
		return l.doubt(ctx, r, false)
	}
	// Before the receipt lets the next prompt go, in this lane or another.
	if !l.target.Proved(got) {
		return false, ErrUnavailable
	}
	if err := l.record(ctx, r.work, r.Anchor, got, r.correlation); err != nil {
		if errors.Is(err, store.ErrStaleReading) {
			return l.doubt(ctx, r, true)
		}
		l.storageFailure(err)
		return false, ErrUncertain
	}
	status, err := l.ledger.ReadReceipt(ctx, r.work.CommandID)
	if err != nil {
		return true, nil
	}
	if status.State != "applied" {
		return l.doubt(ctx, r, true)
	}
	l.mu.Lock()
	l.native = got.Native
	delete(l.items, r.itemID)
	l.mu.Unlock()
	return false, nil
}

// A contradictory reading deserves a notice once. Keep checking at a
// lower frequency while the same process and chat can still prove it.
func (l *Lane) doubt(ctx context.Context, r reader, again bool) (bool, error) {
	if !l.enabled.Load() {
		return false, ErrUnavailable
	}
	l.mu.Lock()
	notified := l.uncertain == r.work.CommandID
	l.mu.Unlock()
	if !notified {
		// During intake the person could have resolved an earlier notice
		// and sent the same message again. Leave that new attempt alone.
		prior, err := l.ledger.ReadReceipt(ctx, r.work.CommandID)
		if err != nil {
			return true, ErrUncertain
		}
		if prior.Resolution != "" || prior.State == "applied" || prior.State == "withdrawn" {
			return false, nil
		}
		if prior.State == "uncertain" {
			if retired, err := l.ledger.PromptRetired(ctx, r.work.CommandID); err != nil || retired {
				return err != nil, err
			}
		}
		l.unproven(r)
		if err := l.ledger.RecordDispatch(ctx, r.work.EffectID, store.Ambiguous); err != nil {
			l.storageFailure(err)
			return false, ErrUncertain
		}
	}
	return again, ErrUncertain
}

// unproven shows a prompt as in doubt. It comes before the store says so:
// from then on the person may send it again, under the same message, and
// nothing here may touch that second attempt.
func (l *Lane) unproven(r reader) {
	l.mu.Lock()
	l.uncertain = r.work.CommandID
	delete(l.items, r.itemID)
	l.mu.Unlock()
	l.target.Uncertain(r.itemID, r.work.Text)
	l.awaitQuiet(doubted{command: r.work.CommandID, effect: r.work.EffectID, reader: &r})
}

// A manual resolution or a later unique reading releases the lane.
func (l *Lane) held(ctx context.Context) bool {
	l.mu.Lock()
	id := l.uncertain
	l.mu.Unlock()
	if id == "" {
		return false
	}
	r, err := l.ledger.ReadReceipt(ctx, id)
	if err != nil {
		l.storageFailure(err)
		return true
	}
	if r.State != "applied" && r.Resolution == "" {
		retired, err := l.ledger.PromptRetired(ctx, id)
		if err != nil {
			l.storageFailure(err)
			return true
		}
		if !retired {
			return true
		}
	}
	l.mu.Lock()
	if l.uncertain == id {
		l.uncertain = ""
	}
	l.mu.Unlock()
	return false
}
