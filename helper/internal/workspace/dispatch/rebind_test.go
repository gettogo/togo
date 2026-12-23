package dispatch

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

type lagging struct {
	Binder
	lag atomic.Int32
}

func (b *lagging) Bind(ctx context.Context, id string) (Binding, error) {
	v, err := b.Binder.Bind(ctx, id)
	switch b.lag.Load() {
	case 1:
		v.Complete, v.Pending = false, 2
	case 2:
		return Binding{}, errors.New("busy")
	}
	return v, err
}

func TestProofOutlivesBindingLag(t *testing.T) {
	for _, mode := range []int32{1, 2} {
		r := newRig(t, false, nil)
		b := &lagging{Binder: r.bind}
		r.lane.bind = b
		appendTurn := r.Term.OnSubmit
		r.Term.OnSubmit = func(string) { b.lag.Store(mode) }
		rec, _, err := r.lane.Submit(t.Context(), "person", "one", "now", "hello")
		if err != nil || rec.Reason != store.AwaitingAgent {
			t.Fatal(rec.State, rec.Reason, err)
		}
		appendTurn("hello")
		time.Sleep(200 * time.Millisecond)
		b.lag.Store(0)
		r.waitStatus(t, "one", "applied")
		if !slices.Equal(r.Term.Submitted(), []string{"hello"}) {
			t.Fatal(r.Term.Submitted())
		}
	}
}

func TestReattachQueuedPrompt(t *testing.T) {
	for _, name := range []string{"resume", "process", "start", "generation", "chat", "image", "stop"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			r := newRig(t, false, nil)
			r.bind.b.ActiveRun = "busy"
			req := harness.SendRequest{Session: r.ID, Mode: "queue", Text: "later"}
			if name == "image" {
				req.Images = []string{"/tmp/image.png"}
			}
			sent, err := r.Engine.Send(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			pending, err := r.db.PendingPrompts(ctx, "chat")
			if err != nil || len(pending) != 1 {
				t.Fatal(pending, err)
			}
			id := pending[0].CommandID
			r.lane.Handback()
			if err := r.db.Close(); err != nil {
				t.Fatal(err)
			}
			r.db, err = store.Open(ctx, r.opts)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.db.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			switch name {
			case "process":
				r.bind.b.Incarnation.PID++
			case "start":
				r.bind.b.Incarnation.Started = r.bind.b.Incarnation.Started.Add(time.Second)
			case "generation":
				r.bind.b.Generation = "new"
			case "chat":
				r.bind.b.Native = "another"
			}
			l, err := Attach(ctx, true, r.Engine, r.db, r.bind, "chat")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Handback()
			r.bind.b.ActiveRun = ""
			if name == "resume" || name == "stop" {
				if l.lookup(sent.Item.ID) == nil {
					t.Fatal("lost queue projection")
				}
				if name == "stop" {
					if got, ok, err := l.Stop(ctx, sent.Item.ID); err != nil || !ok || got.Result != harness.ResultApplied {
						t.Fatal(got, ok, err)
					}
				} else {
					if err := l.Step(ctx); err != nil {
						t.Fatal(err)
					}
					r.waitStatus(t, id, "applied")
					if !slices.Equal(r.Term.Submitted(), []string{"later"}) {
						t.Fatal(r.Term.Submitted())
					}
					return
				}
			}
			r.waitStatus(t, id, "withdrawn")
			reason := store.QueueLost
			if name == "stop" {
				reason = "not_sent" // the person's own doing
			}
			r.wantReceipt(t, id, "withdrawn", reason)
			if !errors.Is(l.Step(ctx), harness.ErrBusy) || len(r.Term.Submitted()) != 0 {
				t.Fatal(r.Term.Submitted())
			}
		})
	}
}

// A temporary loss of the binding after sampling the mark is not a
// rejection of a prompt that was already admitted to the queue.
func TestNotReadyAtClaim(t *testing.T) {
	r := newRig(t, false, nil)
	ctx := t.Context()
	r.bind.b.ActiveRun = "busy"
	if _, _, err := r.lane.Submit(ctx, "person", "one", "queue", "later"); err != nil {
		t.Fatal(err)
	}
	r.bind.b.ActiveRun = ""
	reads := 0
	r.bind.check = func() {
		reads++
		if reads == 2 {
			r.bind.b.Complete = false
		}
	}
	if err := r.lane.Step(ctx); !errors.Is(err, harness.ErrBusy) {
		t.Fatal(err)
	}
	r.waitStatus(t, "one", "accepted")
	if len(r.Term.Pasted()) != 0 {
		t.Fatal(r.Term.Log())
	}
	r.bind.b.Complete = true
	if err := r.lane.Step(ctx); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(t, "one", "applied")
}

type lostPosition struct {
	Ledger
	missed atomic.Bool
}

func (c *lostPosition) RecordReading(ctx context.Context, r store.Reading) error {
	if !c.missed.Swap(true) {
		return store.ErrStaleReading
	}
	return c.Ledger.RecordReading(ctx, r)
}

func TestLateProofAfterUncertain(t *testing.T) {
	for _, restart := range []bool{false, true} {
		r := newRig(t, false, func(l Ledger) Ledger { return &lostPosition{Ledger: l} })
		ctx := t.Context()
		rec, _, err := r.lane.Submit(ctx, "person", "one", "now", "hello")
		if !errors.Is(err, ErrUncertain) || rec.State != "uncertain" {
			t.Fatal(rec.State, err)
		}
		if restart {
			r.lane.Handback()
			l, err := Attach(ctx, true, r.Engine, r.db, r.bind, "chat")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Handback()
		}
		r.waitStatus(t, "one", "applied")
		if !slices.Equal(r.Term.Submitted(), []string{"hello"}) {
			t.Fatal(r.Term.Submitted())
		}
	}
}

// A retry has its own receipt but still comes before a later phone prompt.
func TestRetryDrainsBeforeTheNextPhoneMessageAfterRestart(t *testing.T) {
	ctx := t.Context()
	r := newRig(t, false, nil)
	r.bind.b.ActiveRun = "busy"
	if _, _, err := r.lane.Submit(ctx, "owner", "a", "queue", "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Engine.Send(ctx, harness.SendRequest{Session: r.ID, Mode: "queue", Text: "second"}); err != nil {
		t.Fatal(err)
	}
	r.lane.Handback()
	work, err := r.db.Select(ctx, 1)
	if err != nil || len(work) != 1 || work[0].CommandID != "a" {
		t.Fatal(work, err)
	}
	id := work[0].EffectID
	claim, err := r.db.Claim(ctx, store.ClaimRequest{EffectID: id, Mark: store.Mark{Feed: "previous", Identity: "old"}, Correlation: "first"})
	if err != nil || !claim.Claimed {
		t.Fatal(claim, err)
	}
	if err := r.db.RecordDispatch(ctx, id, store.Ambiguous); err != nil {
		t.Fatal(err)
	}
	prior, err := r.db.ReadReceipt(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	again, err := r.db.Accept(ctx, "owner", "retry", store.Resolve{ConversationID: "chat", Generation: "g", OriginalCommandID: "a", ReceiptRev: prior.Rev, Decision: "send_again"})
	if err != nil || again.State != "accepted" {
		t.Fatal(again, err)
	}
	if err := r.db.Close(); err != nil {
		t.Fatal(err)
	}
	r.db, err = store.Open(ctx, r.opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.db.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	r.bind.b.ActiveRun = ""
	// The service's own drain, as after a helper restart: the second
	// prompt waits for the first turn to be read and then goes by itself.
	token, err := r.bind.QueueToken(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	f := &testRoster{testQueueTokens: testQueueTokens{tokens: map[string]string{r.ID: token}}}
	f.set(r.bind.b)
	s := Start(ctx, r.db, r.Engine, f, f)
	defer s.Close()
	r.waitStatus(t, "retry", "applied")
	first := time.Now()
	for len(r.Term.Submitted()) < 2 {
		if time.Since(first) > unreadPatience {
			t.Fatal("the second prompt never went", r.Term.Submitted())
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Logf("the second prompt went %v after the first was proven", time.Since(first).Round(time.Millisecond))
	if got := r.Term.Submitted(); !slices.Equal(got, []string{"first", "second"}) {
		t.Fatal(got)
	}
}
