package dispatch

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

type cut struct {
	Ledger
	where     string
	claimed   func()
	proved    func()
	selecting func()
}

func (c *cut) wrap(db Ledger) Ledger { c.Ledger = db; return c }
func (c *cut) Accept(ctx context.Context, user, id string, in store.Intent) (workspace.Receipt, error) {
	if c.where == "before" {
		return workspace.Receipt{}, store.ErrUnavailable
	}
	r, err := c.Ledger.Accept(ctx, user, id, in)
	if c.where == "accept" {
		return workspace.Receipt{}, store.ErrUnavailable
	}
	return r, err
}
func (c *cut) Select(ctx context.Context, n int) ([]store.Work, error) {
	if c.selecting != nil {
		c.selecting()
	}
	return c.Ledger.Select(ctx, n)
}
func (c *cut) Claim(ctx context.Context, in store.ClaimRequest) (store.ClaimResult, error) {
	r, err := c.Ledger.Claim(ctx, in)
	if c.where == "claim" {
		return store.ClaimResult{}, store.ErrUnavailable
	}
	if r.Claimed && c.claimed != nil {
		c.claimed()
	}
	return r, err
}
func (c *cut) RecordDispatch(ctx context.Context, id string, outcome store.Outcome) error {
	if c.where == "dispatch" {
		return store.ErrUnavailable
	}
	return c.Ledger.RecordDispatch(ctx, id, outcome)
}
func (c *cut) RecordReading(ctx context.Context, r store.Reading) error {
	if c.where == "proof" {
		return store.ErrUnavailable
	}
	err := c.Ledger.RecordReading(ctx, r)
	if err == nil && c.proved != nil {
		c.proved()
	}
	return err
}

func TestHandbackDoesNotRepeatTheInterruptedCall(t *testing.T) {
	for _, where := range []string{"before", "accept", "claim", "dispatch", "proof"} {
		t.Run(where, func(t *testing.T) {
			ctx := t.Context()
			c := &cut{where: where}
			r := newRig(t, false, c.wrap)
			if _, err := r.Engine.Send(ctx, harness.SendRequest{Session: r.ID, Mode: "now", Text: "old"}); err == nil || r.lane.current() {
				t.Fatal("storage cut reported success or retained ownership")
			}
			var want []string
			if where == "dispatch" || where == "proof" {
				want = append(want, "old")
				r.Settle(2 * time.Second)
			}
			if !slices.Equal(r.Term.Submitted(), want) {
				t.Fatal(r.Term.Submitted())
			}
			if _, err := r.Engine.Send(ctx, harness.SendRequest{Session: r.ID, Mode: "now", Text: "fresh"}); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(r.Term.Submitted(), append(want, "fresh")) {
				t.Fatal(r.Term.Submitted())
			}
			if !errors.Is(r.lane.Step(ctx), harness.ErrBusy) {
				t.Fatal("retired worker acted")
			}
		})
	}
}

func TestStopAfterClaimInterrupts(t *testing.T) {
	c := &cut{}
	r := newRig(t, false, c.wrap)
	ctx := t.Context()
	r.bind.b.ActiveRun = "busy"
	receipt, _, err := r.lane.Submit(ctx, "user", "x", "queue", "text")
	r.bind.b.ActiveRun = ""
	if err != nil {
		t.Fatal(err)
	}
	c.claimed = func() {
		_, handled, err := r.lane.Stop(ctx, receipt.MessageID)
		if !handled || err != nil {
			t.Fatal(handled, err)
		}
	}
	if err := r.lane.Step(ctx); !errors.Is(err, harness.ErrBusy) {
		t.Fatal(err)
	}
	if len(r.Term.Pasted()) != 0 || !slices.Contains(r.Term.KeysSent(), "Escape") {
		t.Fatal(r.Term.Log())
	}
	rct, err := r.db.ReadReceipt(ctx, "x")
	if err != nil || rct.State != "withdrawn" {
		t.Fatal(rct.State, err)
	}
}

func TestAfterPasteFencesEvenLegacyEnter(t *testing.T) {
	r := newRig(t, false, nil)
	ctx := t.Context()
	r.bind.check = func() {
		if r.Term.Line() == "staged" {
			r.lane.Handback()
		}
	}
	receipt, _, err := r.lane.Submit(ctx, "user", "x", "now", "staged")
	if receipt.State != "withdrawn" || receipt.Reason != store.EditorFailure || !errors.Is(err, errEditor) || r.Term.Line() != "staged" {
		t.Fatal(err, r.Term.Log())
	}
	fresh := harness.SendRequest{Session: r.ID, Text: "fresh", Mode: "now"}
	if _, err := r.Engine.Send(ctx, fresh); !errors.Is(err, harness.ErrBusy) {
		t.Fatal(err)
	}
	if len(r.Term.Submitted()) != 0 {
		t.Fatal(r.Term.Submitted())
	}
	r.Term.Show(r.Term.MustCapture("harness/engine/testdata/input/pi-idle.ansi"))
	if _, err := r.Engine.Send(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Term.Submitted(), []string{"fresh"}) {
		t.Fatal(r.Term.Log())
	}
}

func TestNoProofDoesNotResend(t *testing.T) {
	for _, name := range []string{"two copies", "another conversation", "other process"} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, false, nil)
			appendTurn := r.Term.OnSubmit
			r.Term.OnSubmit = func(text string) {
				switch name {
				case "two copies":
					appendTurn(text)
					appendTurn(text)
				case "other process":
					appendTurn(text)
					r.bind.b.Incarnation.PID++
				case "another conversation":
					appendTurn(text)
					r.bind.b.Native = "other"
				}
			}
			ctx := t.Context()
			receipt, _, err := r.lane.Submit(ctx, "user", "x", "now", "once")
			if !errors.Is(err, ErrUncertain) || receipt.State != "uncertain" {
				t.Fatal(receipt.State, err)
			}
			_ = r.lane.Step(ctx)
			if !slices.Equal(r.Term.Submitted(), []string{"once"}) {
				t.Fatal(r.Term.Log())
			}
		})
	}
}

func TestRebindReconcilesLostStorage(t *testing.T) {
	ctx := t.Context()
	c := &cut{}
	r := newRig(t, false, c.wrap)
	r.bind.b.ActiveRun = "busy"
	for _, id := range []string{"claimed", "still-queued"} {
		if _, _, err := r.lane.Submit(ctx, "user", id, "queue", id); err != nil {
			t.Fatal(err)
		}
	}
	c.where = "dispatch"
	r.bind.b.ActiveRun = ""
	if err := r.lane.Step(ctx); !errors.Is(err, ErrUncertain) {
		t.Fatal(err)
	}
	if err := r.db.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := store.Open(ctx, r.opts)
	if err != nil {
		t.Fatal(err)
	}
	r.db = next
	if n, err := next.Recover(ctx); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	lane, err := Attach(ctx, true, r.Engine, next, r.bind, "chat")
	if err != nil {
		t.Fatal(err)
	}
	defer lane.Handback()
	for id, want := range map[string]string{"claimed": "uncertain", "still-queued": "accepted"} {
		got, err := next.ReadReceipt(ctx, id)
		if err != nil || got.State != want {
			t.Fatal(id, got.State, err)
		}
	}
	_ = lane.Step(ctx)
	if !slices.Equal(r.Term.Submitted(), []string{"claimed"}) {
		t.Fatal(r.Term.Submitted())
	}
}

func TestQueueWhenIdleAndChangeOfGeneration(t *testing.T) {
	ctx := t.Context()
	r := newRig(t, false, nil)
	rct, sent, err := r.lane.Submit(ctx, "person", "q1", "queue", "first")
	if err != nil || rct.State != "applied" || sent.Item.User == nil || sent.Item.User.Queued {
		t.Fatal(err, rct.State)
	}
	r.bind.b.ActiveRun = "busy"
	if _, _, err := r.lane.Submit(ctx, "person", "q2", "queue", "wait"); err != nil {
		t.Fatal(err)
	}
	r.bind.b.ActiveRun = ""
	r.bind.b.Generation = "new"
	if err := r.lane.Step(ctx); !errors.Is(err, harness.ErrBusy) {
		t.Fatal(err)
	}
	if !slices.Equal(r.Term.Submitted(), []string{"first"}) {
		t.Fatal(r.Term.Submitted())
	}
}

func TestFirstPromptWithoutFileTieIsUncertain(t *testing.T) {
	r := newRig(t, true, nil)
	r.bind.b.LaunchFile = ""
	got, _, err := r.lane.Submit(t.Context(), "user", "first", "now", "hello")
	if got.Reason == store.AwaitingAgent {
		r.waitStatus(t, "first", "uncertain")
		return
	}
	if !errors.Is(err, ErrUncertain) || got.State != "uncertain" || !slices.Equal(r.Term.Submitted(), []string{"hello"}) {
		t.Fatal(err, got.State, r.Term.Log())
	}
}

func TestOneQueueAndOneClaimAcrossBothEntrypoints(t *testing.T) {
	r := newRig(t, false, nil)
	ctx := t.Context()
	r.bind.b.ActiveRun = "busy"
	legacy := func(text string) error {
		_, err := r.Engine.Send(ctx, harness.SendRequest{Session: r.ID, Text: text, Mode: "queue"})
		return err
	}
	if err := legacy("first"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.lane.Submit(ctx, "u", "two", "queue", "second"); err != nil {
		t.Fatal(err)
	}
	for range 6 {
		if err := legacy("later"); err != nil {
			t.Fatal(err)
		}
	}
	if err := legacy("overflow"); !errors.Is(err, harness.ErrBusy) {
		t.Fatal(err)
	}
	r.bind.b.ActiveRun = ""
	for range 2 {
		if err := r.lane.Step(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(r.Term.Submitted(), []string{"first", "second"}) {
		t.Fatal(r.Term.Submitted())
	}
	rct, err := r.db.ReadReceipt(ctx, "two")
	if err != nil || rct.State != "applied" {
		t.Fatal(err, rct.State)
	}
}

func TestHandbackDuringClaimFencesFreshInput(t *testing.T) {
	c := &cut{}
	r := newRig(t, false, c.wrap)
	ctx := t.Context()
	send := func(text string) error {
		_, err := r.Engine.Send(ctx, harness.SendRequest{Session: r.ID, Text: text, Mode: "now"})
		return err
	}
	c.claimed = func() {
		r.lane.Handback()
		if err := send("racing"); !errors.Is(err, harness.ErrBusy) {
			t.Fatal("writer not fenced", err)
		}
	}
	if err := send("claimed"); !errors.Is(err, errEditor) {
		t.Fatal(err)
	}
	if err := send("after"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Term.Submitted(), []string{"after"}) {
		t.Fatal(r.Term.Submitted())
	}
}

func TestFailedBeforeEnterWithdrawsWithoutRetryingThePaste(t *testing.T) {
	for _, mode := range []string{"now", "queue"} {
		for _, extra := range []string{"", " desk"} {
			r := newRig(t, false, nil)
			ctx := t.Context()
			r.bind.check = func() {
				if r.Term.Line() == "mine" {
					r.bind.check = nil
					r.bind.b.Pending = 1
					if extra != "" {
						if err := r.Term.TypeKeys(ctx, r.ID, extra); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			receipt, _, err := r.lane.Submit(ctx, "user", "x", mode, "mine")
			if !errors.Is(err, errEditor) || receipt.State != "withdrawn" || receipt.Reason != store.EditorFailure {
				t.Fatal(mode, receipt, err)
			}
			r.bind.b.Pending = 0
			_ = r.lane.Step(ctx)
			want := ""
			if extra != "" {
				want = "mine" + extra
			} else if !slices.Equal(r.Term.KeysSent(), []string{"C--"}) {
				t.Fatal("expected Pi undo", r.Term.KeysSent())
			}
			if len(r.Term.Submitted()) != 0 || len(r.Term.Pasted()) != 1 || r.Term.Line() != want {
				t.Fatal(mode, r.Term.Line(), r.Term.Log())
			}
		}
	}
}
