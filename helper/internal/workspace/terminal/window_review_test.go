package terminal

import (
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"testing"
	"time"
)

// Process 4 is replaced by 9 while no helper runs, and 9 asks before its
// records name the chat. No answer reaches either process in that
// moment; a status naming no chat, a question replaced, and a new chat
// named later each keep the session to one conversation online, showing
// what the agent waits on.
func TestANewProcessAskingAfterARestart(t *testing.T) {
	for _, name := range []string{"answer", "unnamed", "changed", "renamed"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			l, items := liveTurn()
			opt := Options{Waiting: l.waiting, SourceEnd: atEnd, Describe: describe("codex", false)}
			r := newRig(t, dir, opt)
			r.session("s1", "codex", "/w", 4)
			publishCodex(r, "s1", "n", 0, items...)
			a, _, _ := liveIn(t, r)
			t.Log("A", a.ID, a.Generation)
			r.close()
			q := question("q2", "turn-2")
			q.Question.Questions[0] = harness.Question{ID: "0", Prompt: "New process question?", Options: []harness.Choice{{ID: "once", Label: "Once"}, {ID: "deny", Label: "Deny"}}}
			q.At = t0.Add(time.Minute)
			l.set(true, engine.Waiting{Session: "s1", Requests: []engine.WaitingRequest{{ID: "q2", Item: q}}})
			r = newRig(t, dir, opt)
			defer r.close()
			spy := &oneOnline{Store: r.st}
			r.term.Attach(spy)
			r.session("s1", "codex", "/w", 9)
			ahead(r)
			ctx := t.Context()
			c, _, req := liveIn(t, r)
			b, err := r.term.Bind(ctx, c.ID)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("B %s %s PID=%d identity=%s answer=%+v, request=%v", c.ID, c.Generation, b.Incarnation.PID, b.Identity, b.Actions["answer"], req.ID)
			if c.Generation == a.Generation || b.Incarnation.PID != 9 {
				t.Fatal("wrong generation")
			}
			switch name {
			case "answer":
				got, w, err := r.st.Admit(ctx, "owner", "answer-1", store.Answer{ConversationID: c.ID, Generation: c.Generation, RunID: req.RunID, RequestID: req.ID, RequestRev: req.Rev, ChoiceID: "once"}, store.Admission{ConversationID: c.ID, Generation: c.Generation})
				t.Logf("admission %+v effect=%q err=%v", got, w.EffectID, err)
				if err != nil || w.EffectID != "" {
					t.Error("unexpected admission")
				}
			case "unnamed":
				publishCodex(r, "s1", "", 0)
				if v := conversationsOf(t, r); len(v) != 1 || v[c.ID] != "online" {
					t.Fatalf("unnamed status changed conversations %v", v)
				}
			case "changed":
				q3 := question("q3", "turn-2")
				l.set(true, engine.Waiting{Session: "s1", Requests: []engine.WaitingRequest{{ID: "q3", Item: q3}}})
				ahead(r)
				os, err := r.st.OpenRequests(ctx, "s1")
				if err != nil {
					t.Fatal(err)
				}
				for _, o := range os {
					if o.Native == "q3" {
						return
					}
					t.Log("still open", o.Native)
				}
				t.Fatal("no q3")
			case "renamed":
				l.set(true, engine.Waiting{Session: "s1", Conversation: "n2", Named: true, Requests: []engine.WaitingRequest{{ID: "q2", Item: q}}})
				publishCodex(r, "s1", "n2", 0, harness.Item{ID: "turn-2", TurnID: "turn-2", Kind: harness.KindTurn, At: q.At, Turn: &harness.TurnBody{State: harness.StateRunning, Started: q.At}}, q)
				st := read(t, r.st)
				t.Logf("after rename: %v twice=%v", conversationsOf(t, r), spy.seen())
				if len(spy.seen()) > 0 {
					t.Fatal("two online")
				}
				for _, o := range st.requests {
					t.Logf("stored in %v %s %s", o.ConversationID, o.Question, o.State)
				}
			}
		})
	}
}
