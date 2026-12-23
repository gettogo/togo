package dispatch

import (
	"crypto/rand"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/procs"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

func TestMain(m *testing.M) {
	enginetest.StandIn()
	os.Exit(m.Run())
}

func openCodeScreen() enginetest.Screen {
	return enginetest.Screen{Rows: []string{"┃", "┃", "┃", "┃  Build · Local Stub", "╹▀▀▀▀"}, Input: 1, Prefix: "┃  "}
}

func openCodeRig(t *testing.T, c *cut) *rig {
	t.Helper()
	return openCodeRigOf(t, c, 0)
}

// openCodeRigOf keeps only so many items in the chat; 0 is the usual.
func openCodeRigOf(t *testing.T, c *cut, items int) *rig {
	t.Helper()
	ctx := t.Context()
	env := support.NewEnv(t, 10*time.Minute)
	pids := support.ProcsOf(t)
	p := new(sessiongen.OpenCode2)
	log, err := sessiongen.Write(env.Home, p, sessiongen.Script{Seed: 42, Start: time.Now().UTC(), Gap: time.Millisecond, Cwd: env.Cwd, Turns: []sessiongen.Turn{{Prompt: "Step 1: desk", Say: 16}}})
	if err != nil {
		t.Fatal(err)
	}
	r := env.RigWith(t, enginetest.Options{Agent: "opencode2", PanePIDs: pids, NoRedact: true, MaxItems: items})
	support.SettleUntil(r, 1)
	r.Term.Show(openCodeScreen())
	r.Term.OnSubmit = func(text string) {
		support.Now(log)
		if err := log.Append(sessiongen.Turn{Prompt: text, Say: 14}); err != nil {
			t.Error(err)
		}
	}
	b := Binding{Binding: terminal.Binding{ConversationID: "chat", SessionID: r.ID, Agent: "opencode", Complete: true, Generation: "g", Availability: "online", Native: p.Session(), Identity: "agent", Actions: map[string]terminal.Action{"send": {Available: true}, "queue": {Available: true}}}}
	b.Incarnation.PID = pids()[0]
	b.Incarnation.Started, err = procs.Started(b.Incarnation.PID)
	if err != nil {
		t.Fatal(err)
	}
	opts := store.Options{Dir: t.TempDir(), HostID: "h", NewID: rand.Text, Now: time.Now}
	db, err := store.Open(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err = db.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if err = db.RecordReading(ctx, store.Reading{ConversationID: "chat", Conversation: &store.ConversationUpdate{ProjectID: "p", Agent: "opencode", Title: "Test", Route: "terminal", Generation: "g", Availability: "online", Actions: map[string]store.Offer{"send": {Available: true}, "queue": {Available: true}}}}); err != nil {
		t.Fatal(err)
	}
	bind := &binding{b: b}
	l, err := Attach(ctx, true, r.Engine, c.wrap(db), bind, "chat")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Handback)
	return &rig{r, l, db, bind, opts, log}
}

func TestOpenCodeProof(t *testing.T) {
	for _, tc := range []string{"once", "claim lost", "before enter", "other user", "later", "old same text"} {
		t.Run(tc, func(t *testing.T) {
			ctx := t.Context()
			c := new(cut)
			r := openCodeRig(t, c)
			claimed := false
			c.claimed = func() {
				if len(r.Term.Log()) != 0 {
					t.Error("terminal input before claim")
				}
				claimed = true
				if tc == "before enter" {
					r.bind.b.Native = "different"
				}
			}
			save := r.Term.OnSubmit
			switch tc {
			case "claim lost":
				c.where = "claim"
			case "other user":
				r.Term.OnSubmit = func(string) { save("desk changed it") }
			case "later", "old same text":
				r.Term.OnSubmit = nil
			}
			rec, _, err := r.lane.Submit(ctx, "person", "one", "now", "Step 1: desk")
			switch tc {
			case "claim lost", "before enter":
				if err == nil || len(r.Term.Log()) > 0 {
					t.Fatal("crossed a failed claim or stale binding", err)
				}
				return
			case "other user":
				if !errors.Is(err, ErrUncertain) {
					t.Fatal(rec.State, err)
				}
				r.waitStatus(t, "one", "uncertain")
				save("Step 1: desk")
				r.waitStatus(t, "one", "applied")
			case "later", "old same text":
				if err != nil || rec.Reason != store.AwaitingAgent {
					t.Fatal(rec.State, rec.Reason, err)
				}
				if tc == "later" {
					save("Step 1: desk")
					r.waitStatus(t, "one", "applied")
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
				r.waitStatus(t, "one", "applied")
			}
			for range 2 {
				_ = r.lane.Step(ctx)
			}
			if !claimed || !slices.Equal(r.Term.Submitted(), []string{"Step 1: desk"}) {
				t.Fatal(claimed, r.Term.Submitted())
			}
		})
	}
}

// A resume restarts the private server. The old writer cannot serve it.
// Only the same named conversation in the same process can recover work.
func TestOpenCodeRebind(t *testing.T) {
	for _, action := range []string{"resume", "show_session"} {
		t.Run(action, func(t *testing.T) { testOpenCodeRebind(t, action) })
	}
}
func testOpenCodeRebind(t *testing.T, action string) {
	for _, changed := range []bool{false, true} {
		r := openCodeRig(t, new(cut))
		ctx := t.Context()
		r.bind.b.ActiveRun = "hold"
		if rec, _, err := r.lane.Submit(ctx, "person", "later", "queue", "after resume"); err != nil || rec.State != "accepted" {
			t.Fatal(rec.State, err)
		}
		before := r.ServerPort()
		var args map[string]any
		if action == "resume" {
			args = map[string]any{"id": r.bind.b.Native}
		}
		if res, err := r.Act(action, "", args); err != nil || res.Result != harness.ResultRelaunched {
			t.Fatal(res.Result, err)
		}
		support.SettleUntil(r.Rig, 1)
		if before == r.ServerPort() || r.lane.current() {
			t.Fatal("old writer survived endpoint replacement")
		}
		r.lane.Handback()
		r.bind.b.ActiveRun = ""
		if changed {
			r.bind.b.Generation = "next"
			if err := r.db.RecordReading(ctx, store.Reading{ConversationID: "chat", Conversation: &store.ConversationUpdate{Generation: "next"}}); err != nil {
				t.Fatal(err)
			}
			receipt, err := r.db.ReadReceipt(ctx, "later")
			if err != nil || receipt.State != "withdrawn" || receipt.Reason == "" || len(r.Term.Submitted()) != 0 {
				t.Fatal(receipt.State, receipt.Reason, err)
			}
			continue
		}
		lane, err := Attach(ctx, true, r.Engine, r.db, r.bind, "chat")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(lane.Handback)
		if err := lane.Step(ctx); err != nil {
			t.Fatal(err)
		}
		r.waitStatus(t, "later", "applied")
		if !slices.Equal(r.Term.Submitted(), []string{"after resume"}) {
			t.Fatal("queued prompt lost or repeated")
		}
	}
}

func TestOpenCodeStop(t *testing.T) {
	r := openCodeRig(t, new(cut))
	r.lane.Handback()
	ctx := t.Context()
	b := r.bind.b
	b.ActiveRun = "turn"
	b.Actions["stop"] = terminal.Action{Available: true}
	f := new(testRoster)
	f.set(b)
	s := Start(ctx, r.db, r.Engine, f, f)
	t.Cleanup(s.Close)
	waitForLane(t, s, "chat")
	run := store.RunUpdate{Native: b.ActiveRun, Phase: "running", StartedAt: time.Now()}
	record := func() {
		t.Helper()
		err := r.db.RecordReading(ctx, store.Reading{ConversationID: "chat", Conversation: &store.ConversationUpdate{Actions: map[string]store.Offer{"stop": {Available: true}, "send": {Available: true}}}, Runs: []store.RunUpdate{run}})
		if err != nil {
			t.Fatal(err)
		}
	}
	record()
	page, err := r.db.Snapshot(ctx, store.SnapshotRequest{})
	if err != nil {
		t.Fatal(err)
	}
	stop := store.Stop{ConversationID: "chat", Generation: b.Generation}
	for _, row := range page.Items {
		if v, ok := row.(*workspace.Run); ok {
			stop.RunID, stop.RunRev = v.ID, v.Rev
		}
	}
	other := b
	other.Native = "other"
	f.set(other)
	if r0, err := s.Command(ctx, "owner", "stale", stop); err != nil || r0.State != "refused" || len(r.API().Posts()) > 0 {
		t.Fatal("stop crossed sessions", r0.State, err)
	}
	f.set(b)
	if r1, err := s.Command(ctx, "owner", "interrupt", stop); err != nil || r1.State != "accepted" {
		t.Fatal(r1.State, r1.Reason, err)
	}
	if calls := r.API().Posts(); len(calls) != 1 || calls[0].Path != "/api/session/"+b.Native+"/interrupt" || calls[0].Method != "POST" || len(r.Term.KeysSent()) != 0 {
		t.Fatal("wrong interrupt target")
	}
	run.Phase, run.EndedAt = "stopped", time.Now()
	record()
	r.waitStatus(t, "interrupt", "applied")
}

// The store routes an old source to the process that produced it.
// A proof after a relaunch must not follow the previous process there.
func TestOpenCodeProofAfterRelaunch(t *testing.T) {
	r := openCodeRig(t, new(cut))
	ctx := t.Context()
	if _, _, err := r.lane.Submit(ctx, "person", "first", "now", "before"); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(t, "first", "applied")
	r.lane.Handback()
	r.bind.b.Generation = "next"
	if err := r.db.RecordReading(ctx, store.Reading{ConversationID: "chat", Conversation: &store.ConversationUpdate{
		Generation: "next", Availability: "online", Actions: map[string]store.Offer{"send": {Available: true}},
	}}); err != nil {
		t.Fatal(err)
	}
	lane, err := Attach(ctx, true, r.Engine, r.db, r.bind, "chat")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lane.Handback)
	if _, _, err = lane.Submit(ctx, "person", "second", "now", "after"); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(t, "second", "applied")
	if !slices.Equal(r.Term.Submitted(), []string{"before", "after"}) {
		t.Fatal("lost or repeated prompt")
	}
}
