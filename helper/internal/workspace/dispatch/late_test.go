package dispatch

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// waitStatus waits for a receipt to read want. A record that lands late
// can leave the receipt uncertain first, and proof arriving after that
// still settles it into applied: the proof candidates include uncertain
// sends (store/proof.go). So an uncertain reading is waited out to a
// longer cap instead of failing the run; a receipt stuck for real still
// fails at the cap.
func (r *rig) waitStatus(t *testing.T, id, want string) {
	t.Helper()
	quick := time.Now().Add(5 * time.Second)
	cap := time.Now().Add(30 * time.Second)
	for {
		got, err := r.db.ReadReceipt(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if got.State == want {
			return
		}
		if got.State == "uncertain" {
			if time.Now().After(cap) {
				t.Fatal(id, got.State, got.Reason)
			}
		} else if time.Now().After(quick) {
			t.Fatal(id, got.State, got.Reason)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestDelayedFirstRecord(t *testing.T) {
	for _, name := range []string{"live", "reopen"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			c := &cut{}
			r := newRig(t, true, c.wrap)
			// The receipt can already say applied while the lane is
			// still adopting the conversation ID from that same proof.
			interleaved := make(chan error, 1)
			c.proved = func() {
				c.proved = nil
				c.selecting = func() { t.Error("selected a new prompt before adopting the first conversation") }
				err := r.lane.Step(ctx)
				c.selecting = nil
				interleaved <- err
			}
			write := r.Term.OnSubmit
			r.Term.OnSubmit = nil
			rec, _, err := r.lane.Submit(ctx, "person", "one", "now", "hello")
			if err != nil || rec.State != "accepted" || rec.Reason != store.AwaitingAgent {
				t.Fatal(rec.State, rec.Reason, err)
			}
			if name == "reopen" {
				r.lane.Handback()
				if err := r.db.Close(); err != nil {
					t.Fatal(err)
				}
				db, err := store.Open(ctx, r.opts)
				if err != nil {
					t.Fatal(err)
				}
				r.db = db
				if n, err := db.Recover(ctx); n != 0 || err != nil {
					t.Fatal(n, err)
				}
				r.bind.b.LaunchFile = "" // process survived but helper's transient hint is gone
				lane, err := Attach(ctx, true, r.Engine, db, r.bind, "chat")
				if err != nil {
					t.Fatal(err)
				}
				defer lane.Handback()
				r.lane = lane
			}
			if _, _, err := r.lane.Submit(ctx, "person", "two", "queue", "and now this"); err != nil {
				t.Fatal(err)
			}
			if err := r.lane.Step(ctx); !errors.Is(err, harness.ErrBusy) {
				t.Fatal(err)
			}
			if name == "live" {
				time.Sleep(5 * time.Second)
			}
			if !slices.Equal(r.Term.Submitted(), []string{"hello"}) {
				t.Fatal(r.Term.Submitted())
			}
			write("hello")
			r.waitStatus(t, "one", "applied")
			if name == "live" {
				select {
				case err := <-interleaved:
					if !errors.Is(err, harness.ErrBusy) {
						t.Fatalf("drained during adoption: %v", err)
					}
				case <-time.After(time.Second):
					t.Fatal("missed proof")
				}
			}
			r.Term.OnSubmit = write
			for until := time.Now().Add(4 * time.Second); ; {
				err := r.lane.Step(ctx)
				if err == nil {
					break
				}
				if !errors.Is(err, harness.ErrBusy) || time.Now().After(until) {
					t.Fatal(err)
				}
				time.Sleep(25 * time.Millisecond)
			}
			r.waitStatus(t, "two", "applied")
			if !slices.Equal(r.Term.Submitted(), []string{"hello", "and now this"}) {
				t.Fatal(r.Term.Submitted())
			}
		})
	}
}

func (r *rig) waitForPiReply(prompts ...string) {
	// The seeded chat can be quiet before the first send reaches the reader.
	r.SettleUntil(2*time.Second, func(st enginetest.State) bool {
		if st.Mission.Summary.Working {
			return false
		}
		asked := false
		for _, it := range st.Items {
			if it.Parent != "" {
				continue
			}
			switch it.Kind {
			case harness.KindUser:
				if it.User != nil && !it.User.Queued && !it.User.Withdrawn {
					asked = slices.Contains(prompts, it.User.Text)
				}
			case harness.KindAssistant:
				if asked {
					return true
				}
			}
		}
		return false
	})
}

func TestLongAndMultilinePiInput(t *testing.T) {
	for _, text := range []string{strings.Repeat("long ", 65) + "line", "first line\nsecond line"} {
		r := newRig(t, false, nil)
		rec, _, err := r.lane.Submit(t.Context(), "person", "one", "now", text)
		if err != nil || rec.State != "applied" {
			t.Fatal(rec.State, rec.Reason, err)
		}
		r.waitForPiReply(text)
		_, err = r.Engine.Send(t.Context(), harness.SendRequest{Session: r.ID, Mode: "now", Text: text})
		if err != nil || !slices.Equal(r.Term.Submitted(), []string{text, text}) {
			t.Fatal(err, r.Term.Log())
		}
	}
}

func TestTerminalHeadReturnsToPiProof(t *testing.T) {
	ctx := t.Context()
	r := newRig(t, false, nil)
	r.bind.b.ActiveRun = "busy"
	submit := func(id, text string) string {
		got, _, err := r.lane.Submit(ctx, "u", id, "queue", text)
		if err != nil {
			t.Fatal(id, err)
		}
		return got.MessageID
	}
	submit("first", "ordinary")
	submit("slash", "/model")
	cancel := submit("stop", "/quit")
	if result, ok, err := r.lane.Stop(ctx, cancel); !ok || err != nil || result.Result != harness.ResultApplied {
		t.Fatal(result, err)
	}
	submit("shell", "!echo example")
	path := "/tmp/one image.png"
	res, err := r.Engine.Send(ctx, harness.SendRequest{Session: r.ID, Text: "look", Images: []string{path}, Mode: "queue"})
	if err != nil || res.Item.User == nil || !res.Item.User.Queued || len(res.Item.User.Images) != 1 {
		t.Fatal(err, res.Item.User)
	}
	submit("last", "back to chat")
	if _, _, err := r.lane.Submit(ctx, "u", "now", "now", "/model"); !errors.Is(err, harness.ErrBusy) {
		t.Fatal(err)
	}
	r.bind.b.ActiveRun = ""
	image := harness.Together("look", []string{path})
	want := []string{"ordinary", "/model", "!echo example", image, "back to chat"}
	for _, prompt := range want {
		if err := r.lane.Step(ctx); err != nil {
			t.Fatal(err)
		}
		// The mapped phone echo carries the path separately in Images.
		// A replay of the raw Pi record includes it in the text.
		if prompt == image {
			r.waitForPiReply(image, "look")
		} else {
			r.waitForPiReply(prompt)
		}
	}
	if !slices.Equal(r.Term.Submitted(), want) {
		t.Fatal(r.Term.Submitted())
	}
	for _, id := range []string{"first", "slash", "shell", "last"} {
		rec, err := r.db.ReadReceipt(ctx, id)
		want := "applied"
		if id == "slash" || id == "shell" {
			want = "settled"
		}
		if err != nil || rec.State != want || (rec.Reason == "sent_only") != (want == "settled") {
			t.Fatal(id, rec.State, rec.Reason, err)
		}
	}
}

func TestMissingMarkWithdrawsInsteadOfSpinning(t *testing.T) {
	r := newRig(t, false, nil)
	ctx := t.Context()
	path := r.log.Mains[0]
	if err := os.Rename(path, path+".moved"); err != nil {
		t.Fatal(err)
	}
	got, _, err := r.lane.Submit(ctx, "person", "q", "queue", "ask")
	if err == nil || got.State != "withdrawn" || got.Reason != store.RecordMissing || r.notice(t, got.Reason) != got.Reason+" ask" {
		t.Fatal(err, got.State, got.Reason)
	}
	if pending, err := r.db.PendingPrompts(ctx, "chat"); err != nil || len(pending) != 0 {
		t.Fatal(pending, err)
	}
	if len(r.Term.Pasted()) > 0 {
		t.Fatal(r.Term.Log())
	}
}

func TestFirstPromptWaitEndsOnAnyChangeOfTarget(t *testing.T) {
	for _, change := range []string{"process", "chat", "generation", "cancel", "busy", "lost action"} {
		t.Run(change, func(t *testing.T) {
			r := newRig(t, true, nil)
			r.lane.initial.Identity = "launch"
			r.lane.native = "proven"
			b := &r.bind.b
			b.Identity, b.Complete, b.Passing = "launch", false, true
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			probes := 0
			r.bind.check = func() {
				probes++
				if probes == 1 {
					if change == "cancel" {
						cancel()
					}
					if change == "busy" {
						b.ActiveRun = "running"
					}
					return
				}
				if probes != 2 {
					t.Fatal("kept waiting after", change)
				}
				b.Identity, b.Native, b.Complete, b.Passing = "agent", "proven", true, false
				switch change {
				case "process":
					b.Incarnation.PID++
				case "chat":
					b.Native = "another"
				case "generation":
					b.Generation = "changed"
				case "lost action":
					delete(b.Actions, "send")
				}
			}
			if _, ok := r.lane.admissionBinding(ctx, "now"); ok {
				t.Fatal("accepted after", change)
			}
			want := 2
			if change == "cancel" || change == "busy" {
				want = 1
			}
			if probes != want || len(r.Term.Pasted()) != 0 {
				t.Fatal(probes, r.Term.Log())
			}
		})
	}
}

func TestFirstPromptWaitsThroughTheMappersPartialTurn(t *testing.T) {
	r := newRig(t, true, nil)
	l := r.lane
	l.initial.Identity = "launch"
	l.native = "proven"
	b := &r.bind.b
	b.Identity, b.Complete, b.Passing = "launch", false, true
	reads := 0
	r.bind.check = func() {
		reads++
		switch reads {
		case 1: // Proof already read the new file.
		case 2, 3:
			// The mapper has published the user entry but has not caught
			// up with the assistant's stop in the very same file.
			b.Identity, b.Native, b.ActiveRun = "agent", "proven", "turn-1"
		case 4:
			b.ActiveRun, b.Passing, b.Complete = "", false, true
		default:
			t.Fatal("retried after the turn settled")
		}
	}
	got, ok := l.admissionBinding(t.Context(), "now")
	if !ok || !got.idle() || reads != 4 || len(r.Term.Log()) != 0 {
		t.Fatal("lost the offered send", reads, ok)
	}
}

func TestQueuedPromptCanWaitForAnOverlappingSourceSample(t *testing.T) {
	r := newRig(t, false, nil)
	b := &r.bind.b
	r.lane.initial.Identity = "agent"
	b.Identity, b.ActiveRun, b.Complete, b.Passing = "agent", "running", false, true
	reads := 0
	r.bind.check = func() {
		reads++
		if reads == 2 {
			b.Complete, b.Passing = true, false
		}
	}
	got, ok := r.lane.admissionBinding(t.Context(), "queue")
	if !ok || reads != 2 || got.ActiveRun != "running" || len(r.Term.Log()) != 0 {
		t.Fatal("lost a queued send during a transient sample", reads, ok)
	}

	// A passing probe for a different chat cannot authorize the send.
	b.Native, b.Complete, b.Passing = "another", false, true
	if _, ok := r.lane.admissionBinding(t.Context(), "queue"); ok || reads != 3 {
		t.Fatal("waited across a chat change")
	}
}
