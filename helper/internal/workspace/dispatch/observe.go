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
)

// A saved reader cannot invoke the typist. FileKey, not the launch
// path, identifies a file Pi had yet to create at claim time.
type reader struct {
	Anchor              source.PiAnchor
	PID                 int
	Started             time.Time
	work                store.Work
	itemID, correlation string
}

func (r reader) encode() (string, error) {
	b, err := json.Marshal(r)
	return string(b), err
}

func (l *Lane) resume(p store.PendingPrompt) error {
	var r reader
	if p.Reason != store.AwaitingAgent || json.Unmarshal([]byte(p.Proof), &r) != nil || r.Anchor.Identity == "" {
		return harness.ErrBusy
	}
	r.work = store.Work{EffectID: p.EffectID, CommandID: p.CommandID, Generation: p.Generation, ConversationID: l.initial.ConversationID, Text: p.Text}
	r.itemID, r.correlation = p.MessageID, p.Correlation
	l.writing.Lock()
	defer l.writing.Unlock()
	l.watch(r)
	return nil
}

// Look once before returning a receipt. If Pi is still working, continue
// independently of the RPC and of the terminal writer. The reader never
// expires solely because the model took a long time to answer.
func (l *Lane) watch(r reader) error {
	pending, err := l.observe(r)
	if !pending {
		return err
	}
	go func() {
		delay := 100 * time.Millisecond
		for l.enabled.Load() {
			select {
			case <-l.closed:
				return
			case <-time.After(delay):
			}
			// Applying the receipt opens the queue in SQLite before
			// the lane adopts Pi's first conversation ID. Keep those
			// two steps together without taking the pane lease.
			l.writing.Lock()
			more, _ := l.observe(r)
			l.writing.Unlock()
			if !more {
				return
			}
			delay = min(2*delay, time.Second)
		}
	}()
	return nil
}

func (l *Lane) observe(r reader) (bool, error) {
	if !l.enabled.Load() {
		return false, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	b, ok := l.binding(ctx)
	process := engine.PiProcess{PID: r.PID, Started: r.Started, Native: r.Anchor.Conversation, LaunchFile: b.LaunchFile}
	if ok && b.Generation == r.work.Generation && b.Incarnation.PID == r.PID && b.Incarnation.Started.Equal(r.Started) {
		got, err := l.target.Intake(ctx, process, r.Anchor, r.work.Text)
		if errors.Is(err, source.ErrPiPending) || errors.Is(err, context.DeadlineExceeded) {
			return true, nil
		}
		if err == nil {
			after, ok := l.binding(ctx)
			if ok && (after.Native == "" || after.Native == got.Native) {
				if err := l.record(ctx, r.work, r.Anchor, got, r.correlation); err != nil {
					if !errors.Is(err, store.ErrStaleReading) {
						l.Handback()
						return false, ErrUncertain
					}
				} else {
					status, err := l.ledger.ReadReceipt(ctx, r.work.CommandID)
					if err != nil {
						l.Handback()
						return false, ErrUncertain
					}
					if status.State == "applied" {
						l.mu.Lock()
						l.native = got.Native
						delete(l.items, r.itemID)
						l.mu.Unlock()
						return false, nil
					}
				}
			}
		}
	}
	if !l.enabled.Load() {
		return false, ErrUnavailable
	}
	if err := l.ledger.RecordDispatch(ctx, r.work.EffectID, store.Ambiguous); err != nil {
		l.Handback()
		return false, ErrUncertain
	}
	l.unproven(r.work.CommandID, r.itemID, r.work.Text)
	return false, ErrUncertain
}

func (l *Lane) unproven(command, id, text string) {
	l.mu.Lock()
	l.uncertain = command
	delete(l.items, id)
	l.mu.Unlock()
	l.target.Uncertain(id, text)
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
		l.Handback()
		return true
	}
	if r.State != "applied" && r.Resolution == "" {
		return true
	}
	l.mu.Lock()
	if l.uncertain == id {
		l.uncertain = ""
	}
	l.mu.Unlock()
	return false
}
