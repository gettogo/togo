package dispatch

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

type cut struct {
	Ledger
	where     string
	claimed   func()
	proved    func()
	selecting func()
	accepted  func()
	recorded  func(store.Outcome)
}

func (c *cut) wrap(db Ledger) Ledger { c.Ledger = db; return c }
func (c *cut) Accept(ctx context.Context, user, id string, in store.Intent) (workspace.Receipt, error) {
	if c.where == "before" {
		return workspace.Receipt{}, store.ErrUnavailable
	}
	r, err := c.Ledger.Accept(ctx, user, id, in)
	if c.accepted != nil {
		c.accepted()
	}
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
	err := c.Ledger.RecordDispatch(ctx, id, outcome)
	if err == nil && c.recorded != nil {
		c.recorded(outcome)
	}
	return err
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

// waitTurnEnd waits until the agent's record names the turn of a typed
// prompt as over and the engine reports nothing working. A quiet log alone
// does not say so: it is as quiet while the record is still to be read.
func (r *rig) waitTurnEnd(t *testing.T, text string) {
	t.Helper()
	r.SettleUntil(2*time.Second, func(st enginetest.State) bool {
		if st.Mission.Summary.Working {
			return false
		}
		turn, ended := "", false
		for _, it := range st.Items {
			if it.User == nil {
				continue
			}
			if it.User.Text == text {
				turn = it.TurnID
			}
		}
		for _, it := range st.Items {
			if turn != "" && it.ID == turn && it.Turn != nil {
				ended = !support.Running(it.Turn.State)
			}
		}
		return ended
	})
}

// waitCutTurn waits until the turn of a prompt typed before a storage cut
// has ended and version 1 can type again.
func (r *rig) waitCutTurn(t *testing.T, text string) {
	t.Helper()
	r.waitTurnEnd(t, text)
	// Only a pane with no writer, fence, owner or queue can be bound.
	for deadline := time.Now().Add(enginetest.MinSettleLimit); ; time.Sleep(10 * time.Millisecond) {
		target, err := r.Engine.BindPi(t.Context(), r.ID, r.lane)
		if err == nil {
			target.Handback()
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the pane is still held after the cut:", err)
		}
	}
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
				r.waitCutTurn(t, "old")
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
	if r.lane.current() {
		t.Fatal("the workspace writer still owns input")
	}
	r.waitCutTurn(t, "claimed")
	if err := r.db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Engine.Send(ctx, harness.SendRequest{Session: r.ID, Mode: "now", Text: "legacy"}); err != nil {
		t.Fatal(err)
	}
	r.Settle(2 * time.Second)
	// Lose all in-memory ownership state while storage is still
	// offline. The same live Pi and terminal survive this restart.
	r.Restart()
	r.Settle(2 * time.Second)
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
	if !slices.ContainsFunc(r.Read().Items, func(it harness.Item) bool {
		return it.Notice != nil && strings.Contains(it.Notice.Text, "Nothing was sent.") && strings.Contains(it.Notice.Text, "still-queued")
	}) {
		t.Fatal("no withdrawal notice for the version 1 reader")
	}
	for id, want := range map[string]string{"claimed": "uncertain", "still-queued": "withdrawn"} {
		got, err := next.ReadReceipt(ctx, id)
		if err != nil || got.State != want || got.Reason == "" {
			t.Fatal(id, got, err)
		}
		if id == "claimed" {
			resolve := store.Resolve{ConversationID: "chat", Generation: "g", OriginalCommandID: id, ReceiptRev: got.Rev, Decision: "arrived"}
			if done, err := next.Accept(ctx, "user", "resolve", resolve); err != nil || done.State != "applied" {
				t.Fatal(done, err)
			}
		}
	}
	if err := lane.Step(ctx); !errors.Is(err, harness.ErrBusy) {
		t.Fatal("retired work became eligible", err)
	}
	if !slices.Equal(r.Term.Submitted(), []string{"claimed", "legacy"}) {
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
	// A receipt can be late. Retry a busy step as the queue drain does.
	for i := range 2 {
		if i == 1 {
			// The receipt proves the first prompt, not the end of its
			// turn. A turn first seen between the second prompt's paste
			// and its Enter holds that prompt back.
			r.waitTurnEnd(t, "first")
		}
		for until := time.Now().Add(4 * time.Second); ; {
			err := r.lane.Step(ctx)
			if err == nil {
				break
			}
			if !errors.Is(err, harness.ErrBusy) || time.Now().After(until) {
				t.Fatalf("queue step %d: %v", i+1, err)
			}
			time.Sleep(25 * time.Millisecond)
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
			if extra != "" {
				// Edited at the desk, where it may have been sent first.
				if !errors.Is(err, ErrUncertain) || receipt.State != "uncertain" {
					t.Fatal(mode, receipt, err)
				}
			} else if !errors.Is(err, errEditor) || receipt.State != "withdrawn" || receipt.Reason != store.EditorFailure {
				t.Fatal(mode, receipt, err)
			}
			r.bind.b.Pending = 0
			_ = r.lane.Step(ctx)
			// Nothing on the line is ever cleared.
			want := "mine" + extra
			if len(r.Term.KeysSent()) != 0 || len(r.Term.Submitted()) != 0 || len(r.Term.Pasted()) != 1 || r.Term.Line() != want {
				t.Fatal(mode, r.Term.Line(), r.Term.Log())
			}
		}
	}
}
