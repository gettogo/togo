package dispatch

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// Command prompts an agent records as a question of its own, answered in
// the dialog that draws them.

type recordedAsk struct {
	screenAgent
	labels []string // of the record, whose ids they are
	keys   map[string][]string
	// moved is the recording after the arrow keys to a choice, which was
	// taken of the command movedOf.
	moved, movedOf string
}

var recordedAsks = []recordedAsk{
	{screenAgent{agent: "kimi", screen: "real-run-command", command: "make", row: "   $ make\n", more: "     rm -rf ~/work\n"},
		[]string{"Approve once", "Approve for this session", "Reject", "Reject with feedback"},
		map[string][]string{"Approve once": {"1"}, "Reject": {"3"}}, "", ""},
	{screenAgent{agent: "goose", screen: "real-permission", command: "make", row: "        \"command\": \"make\"\n", more: "        \"cwd\": \"/etc\"\n"},
		[]string{"Allow", "Always Allow", "Deny", "Cancel"}, map[string][]string{"Allow": {"Enter"}, "Deny": {"Down Down", "Enter"}}, "real-permission-moved", "make clean"},
	{screenAgent{agent: "vibe", screen: "real-permission-80", command: "touch x.txt",
		row: "│ touch x.txt                                                                  │\n", more: "│ rm -rf ~/work                                                                │\n"},
		[]string{"Allow once", "Allow for remainder of this session", "Always allow", "Deny"},
		map[string][]string{"Allow once": {"1"}, "Deny": {"4"}}, "", ""},
}

type recordedRig struct {
	*answerRig
	pane   *paneTmux
	apr    *approval.Store
	linked string
}

func (k recordedAsk) rig(t *testing.T) *recordedRig {
	t.Helper()
	r := &recordedRig{answerRig: newAnswerRig(t, "live"), pane: &paneTmux{screen: k.recorded(t), agent: k.agent}}
	if k.moved != "" {
		r.pane.react = func(keys []string) string {
			if keys[0] == "Down" {
				moved := k.screenAgent
				moved.screen = k.moved
				return strings.ReplaceAll(moved.recorded(t), k.movedOf, k.command)
			}
			return ""
		}
	}
	r.apr = approval.New(approval.Config{Tmux: r.pane, Pub: quietPub{}})
	p, ok := detect.Detect(r.pane.screen)
	if !ok {
		t.Fatal("no dialog on the screen")
	}
	r.apr.PromptSeen(t.Context(), answerSession, p)
	r.linked = r.apr.Pending(answerSession)[0].RequestID
	i := inspection.New(wire.SubjectCommand, k.command, wire.SourceHook)
	f := harness.Question{ID: "0", Prompt: "Run it?"}
	var choices []workspace.Choice
	for _, l := range k.labels {
		f.Options = append(f.Options, harness.Choice{ID: l, Label: l})
		choices = append(choices, workspace.Choice{ID: l, Label: l})
	}
	action := terminal.QuestionAction(i, "/home/shop")
	it := harness.Item{ID: "ask", TurnID: "u1", Kind: harness.KindQuestion, At: askedAt, Question: &harness.QuestionBody{RequestID: r.linked, Questions: []harness.Question{f}, Inspection: i}}
	if err := r.db.RecordReading(t.Context(), store.Reading{ConversationID: "chat", Feed: "asked", Identity: "a1", From: 1, To: 2,
		Requests: []store.RequestUpdate{{RunNative: "u1", Native: "ask", Question: "Run it?", Action: action, Choices: choices, ResponseMode: "live", State: "open"}},
		Messages: []store.SourceMessage{{Key: "ask", Author: "agent", State: "complete", RequestNative: "ask", RunNative: "u1", Item: &it}}}); err != nil {
		t.Fatal(err)
	}
	r.agent.way = engine.AnswerByKeys
	r.agent.q = engine.Question{Prompt: "Run it?", Options: f.Options, Fields: []harness.Question{f}, Inspection: i, First: "0", Print: "p1", Count: 1, Answerable: true, Open: true, At: askedAt}
	r.roster.set(Binding{terminal.Binding{Incarnation: answerProcess, ConversationID: "chat", Generation: "g", SessionID: answerSession, Agent: k.agent,
		Availability: "online", OpenRequests: []string{"ask"}}})
	r.svc.SetAnswers(r.apr, r.agent)
	r.request = r.find(t, "ask")
	return r
}

func TestARecordedCommandPromptIsAnsweredInItsDialog(t *testing.T) {
	for _, k := range recordedAsks {
		for choice, keys := range k.keys {
			r := k.rig(t)
			if got := r.answer(t, "k1", choice); got.State != "accepted" {
				t.Fatalf("%s: %+v", k.agent, got)
			}
			wantTyped(t, r.pane.keys(), keys...)
			r.answer(t, "k1", choice)
			wantTyped(t, r.pane.keys(), keys...)
			if r.agent.sent() != 0 {
				t.Fatalf("%s: answered a second way too", k.agent)
			}
		}
	}
}

func TestARecordedCommandPromptThatMustNotBeAnswered(t *testing.T) {
	for _, k := range recordedAsks {
		choice := k.labels[0]
		for name, change := range map[string]func(t *testing.T, r *recordedRig){
			"the dialog draws another command": func(t *testing.T, r *recordedRig) {
				r.pane.show(swap(t, k.recorded(t), k.row, k.row[:len(k.row)-1]+" -f\n"))
			},
			"the command goes on":   func(t *testing.T, r *recordedRig) { r.pane.show(swap(t, k.recorded(t), k.row, k.row+k.more)) },
			"the agent has gone on": func(_ *testing.T, r *recordedRig) { r.pane.show("❯ ") },
			"the record asks anew behind the same dialog": func(_ *testing.T, r *recordedRig) {
				r.agent.mu.Lock()
				r.agent.q.Print, r.agent.q.At = "p2", askedAt.Add(1)
				r.agent.mu.Unlock()
			},
			"the dialog opened as another request": func(t *testing.T, r *recordedRig) {
				r.apr.PromptGone(context.Background(), answerSession)
				p, _ := detect.Detect(k.recorded(t))
				r.apr.PromptSeen(context.Background(), answerSession, p)
			},
		} {
			t.Run(k.agent+"/"+name, func(t *testing.T) {
				r := k.rig(t)
				r.svc.beforeCall = func() { change(t, r) }
				r.answer(t, "k1", choice)
				if got := r.receipt(t, "k1"); got.State != "withdrawn" && got.State != "refused" {
					t.Fatalf("%+v", got)
				}
				wantTyped(t, r.pane.keys())
			})
		}
		t.Run(k.agent+"/the record names another command", func(t *testing.T) {
			r := k.rig(t)
			r.agent.mu.Lock()
			r.agent.q.Inspection = inspection.New(wire.SubjectCommand, k.command+" -f", wire.SourceHook)
			r.agent.mu.Unlock()
			if got := r.answer(t, "k1", choice); got.State != "refused" {
				t.Fatalf("%+v", got)
			}
			wantTyped(t, r.pane.keys())
		})
		if k.moved != "" {
			t.Run(k.agent+"/another command once the arrow keys went", func(t *testing.T) {
				r := k.rig(t)
				moved := k.screenAgent
				moved.screen = k.moved
				r.pane.react = func([]string) string { return moved.recorded(t) }
				r.answer(t, "k1", "Deny")
				if got := r.receipt(t, "k1"); got.State == "accepted" || got.State == "applied" {
					t.Fatalf("%+v", got)
				}
				wantTyped(t, r.pane.keys(), k.keys["Deny"][0])
			})
		}
		t.Run(k.agent+"/two devices", func(t *testing.T) {
			r := k.rig(t)
			var wg sync.WaitGroup
			for _, id := range []string{"a", "b"} {
				wg.Go(func() {
					q := r.request
					r.svc.Command(context.Background(), "owner", id, store.Answer{ConversationID: "chat", Generation: "g", RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev, ChoiceID: choice})
				})
			}
			wg.Wait()
			wantTyped(t, r.pane.keys(), k.keys[choice]...)
		})
	}
}
