package dispatch

import (
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// Issue Stop synchronously inside a real target write. Any wait for
// either lock would deadlock, and a missed fence lets Enter through.
func TestStopBypassesPiWriter(t *testing.T) {
	for _, phase := range []string{"before paste", "before enter", "after enter"} {
		t.Run(phase, func(t *testing.T) {
			r, f, s := serveRig(t)
			ctx := t.Context()
			b := r.bind.b
			b.Actions = map[string]terminal.Action{"send": {Available: true}, "stop": {Available: true}}
			f.set(b)
			l := waitForLane(t, s, "chat")
			started := time.Now()
			run := store.RunUpdate{Native: "r1", Phase: "running", StartedAt: started}
			record := func() {
				t.Helper()
				err := r.db.RecordReading(ctx, store.Reading{ConversationID: "chat", Conversation: &store.ConversationUpdate{Actions: map[string]store.Offer{"send": {Available: true}, "stop": {Available: true}}}, Runs: []store.RunUpdate{run}})
				if err != nil {
					t.Fatal(err)
				}
			}
			var stopped bool
			r.Term.OnInterrupt = func(key string) {
				if key != "Escape" || stopped {
					t.Fatal("extra interrupt", key)
				}
				stopped = true
				run.Phase, run.EndedAt = "stopped", time.Now()
				record()
				b.ActiveRun = ""
				f.set(b)
			}
			interrupt := func() {
				t.Helper()
				b.ActiveRun = run.Native
				f.set(b)
				record()
				page, err := r.db.Snapshot(ctx, store.SnapshotRequest{})
				if err != nil {
					t.Fatal(err)
				}
				stop := store.Stop{ConversationID: "chat", Generation: "g"}
				for _, it := range page.Items {
					if row, ok := it.(*workspace.Run); ok {
						stop.RunID, stop.RunRev = row.ID, row.Rev
					}
				}
				for _, next := range []string{"waiting", "running"} {
					run.Phase = next
					record()
				}
				first, err := s.Command(ctx, "owner", "stop", stop)
				if err != nil || first.State != "accepted" || !stopped {
					t.Fatal("interrupt", first, err)
				}
				r.waitStatus(t, "stop", "applied")
				again, err := s.Command(ctx, "owner", "second", stop)
				if err != nil || again.State != "applied" || again.Reason != "run_ended" {
					t.Fatal("repeat stop", again, err)
				}
			}
			r.Term.OnSubmit = func(string) {
				if phase == "after enter" {
					interrupt()
				}
			}
			claim := func(source.PiAnchor) error {
				if phase == "before paste" {
					interrupt()
				}
				return nil
			}
			check := func() bool {
				if phase == "before enter" && len(r.Term.Pasted()) > 0 && !stopped {
					interrupt()
				}
				return true
			}
			_, err := l.target.Write(ctx, b.process(), "test", "input", nil, claim, check)
			if !stopped {
				t.Fatal("Stop never reached Pi", err)
			}
			if phase == "before paste" && len(r.Term.Pasted()) != 0 {
				t.Fatal("paste after stop")
			}
			want := []string{"Escape"}
			if phase == "after enter" {
				want = []string{"Enter", "Escape"}
			}
			if !slices.Equal(r.Term.KeysSent(), want) {
				t.Fatal("keys", r.Term.KeysSent())
			}
		})
	}
}

func TestWorkspaceTerminalCommands(t *testing.T) {
	for _, text := range []string{"/help", "!echo hello"} {
		t.Run(text[:1], func(t *testing.T) {
			r, f, s := serveRig(t)
			f.set(r.bind.b)
			waitForLane(t, s, "chat")
			ctx := t.Context()
			in := store.Send{ConversationID: "chat", Generation: "g", Mode: "now", Content: &store.Content{Text: text}}
			first, err := s.Command(ctx, "owner", "terminal", in)
			if err != nil || first.State != "accepted" {
				t.Fatal(first, err)
			}
			r.waitStatus(t, "terminal", "settled")
			again, err := s.Command(ctx, "owner", "terminal", in)
			if err != nil || again.State != "settled" || again.Reason != "sent_only" || !slices.Equal(r.Term.Submitted(), []string{text}) {
				t.Fatal(again, err, r.Term.Submitted())
			}
		})
	}
}

// A transcript may be behind, or fail entirely, just when a person
// wants to stop the agent. Its last verified run is still stoppable.
func TestStopWithoutReadyWriter(t *testing.T) {
	for _, name := range []string{"behind", "handback", "no lane", "other process", "other chat", "next run"} {
		t.Run(name, func(t *testing.T) {
			r, f, s := serveRig(t)
			ctx := t.Context()
			b := r.bind.b
			b.ActiveRun = "turn"
			if name != "no lane" {
				f.set(b)
				l := waitForLane(t, s, "chat")
				if name == "handback" {
					l.Handback()
				}
			}
			run := store.RunUpdate{Native: "turn", Phase: "running", StartedAt: time.Now()}
			record := func() {
				if err := r.db.RecordReading(ctx, store.Reading{ConversationID: "chat", Conversation: &store.ConversationUpdate{Actions: map[string]store.Offer{"stop": {Reason: "reader unavailable"}}}, Runs: []store.RunUpdate{run}}); err != nil {
					t.Fatal(err)
				}
			}
			record()
			page, err := r.db.Snapshot(ctx, store.SnapshotRequest{})
			if err != nil {
				t.Fatal(err)
			}
			stop := store.Stop{ConversationID: "chat", Generation: "g"}
			for _, it := range page.Items {
				if row, ok := it.(*workspace.Run); ok {
					stop.RunID, stop.RunRev = row.ID, row.Rev
				}
			}
			b.Complete, b.Pending, b.Passing = false, 3, true
			b.Actions = nil
			switch name {
			case "other process":
				b.Incarnation.Started = b.Incarnation.Started.Add(time.Second)
			case "other chat":
				b.Native = "new"
			case "next run":
				b.ActiveRun = "next"
			case "handback", "no lane":
				b.ActiveRun = ""
			}
			f.set(b)
			r.Term.OnInterrupt = func(string) { run.Phase, run.EndedAt = "stopped", time.Now(); record() }
			got, err := s.Command(ctx, "owner", "stop", stop)
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "behind", "handback", "no lane":
				if got.State != "accepted" || !slices.Equal(r.Term.KeysSent(), []string{"Escape"}) {
					t.Fatal(got, r.Term.KeysSent())
				}
				r.waitStatus(t, "stop", "applied")
			default:
				if got.State == "accepted" || len(r.Term.KeysSent()) != 0 {
					t.Fatal(got, r.Term.KeysSent())
				}
			}
		})
	}
}
