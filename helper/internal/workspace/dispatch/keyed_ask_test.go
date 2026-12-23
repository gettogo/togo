package dispatch

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// Questions of one list, as recorded from the agents that take keys only,
// typed by the real driver on a pane the test controls.

type keyedAsk struct {
	agent, prompt string
	// above is the name the record gives the question, which Copilot CLI
	// draws over its choices.
	above  string
	labels []string
	// screens are the recordings after each key of an answer of pick; the
	// last key takes the dialog away.
	screens []string
	pick    string
	keys    []string
}

var keyedAsks = []keyedAsk{
	{"copilot", "Which color should I use for the README title?", "README title color", []string{"Red", "Green", "Blue"},
		[]string{"copilot/real-ask-single", "copilot/real-ask-single-moved"}, "Green", []string{"Down", "Enter"}},
	{"kimi", "Which colour should the banner use?", "", []string{"Red", "Green", "Blue"},
		[]string{"kimi/real-ask-single", "../../harness/adapters/kimi/testdata/screens/real-q1-after-2"}, "Green", []string{"2", "Enter"}},
	{"vibe", "Which database should we use?", "", []string{"Postgres", "SQLite", "MongoDB"}, []string{"vibe/real-ask-single"}, "SQLite", []string{"2"}},
}

func (k keyedAsk) screen(t *testing.T, i int) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "detect", "testdata", k.screens[i]+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// keyedEngine is the engine for one question: its item, and its answers
// typed by the approval store, which it asks as the real one does.
type keyedEngine struct {
	fakeAgent
	apr *approval.Store
}

func (e *keyedEngine) Act(ctx context.Context, req harness.ActionRequest) (harness.ActionResult, error) {
	var answers map[string][]string
	if err := json.Unmarshal(req.Args["answers"], &answers); err != nil {
		return harness.ActionResult{}, err
	}
	e.mu.Lock()
	f := e.q.Fields[0]
	e.calls = append(e.calls, req)
	e.mu.Unlock()
	open := func() bool { q, _ := e.QuestionAt(ctx, req.Session, req.Target); return q.Open }
	// What the engine hands the driver (harness/engine keyedAnswers).
	a := approval.AskAnswer{Above: f.Header, Prompt: f.Prompt, Labels: answers[f.ID]}
	for i, o := range f.Options {
		a.Choices = append(a.Choices, o.Label)
		if slices.Contains(a.Labels, o.ID) {
			a.Picks = append(a.Picks, i+1)
		}
	}
	if err := e.apr.AnswerChoiceOpen(ctx, req.Session, []approval.AskAnswer{a}, open); err != nil {
		return harness.ActionResult{Result: harness.ResultFailed, Message: err.Error(), Reason: map[bool]string{true: harness.ReasonDoubt}[strings.Contains(err.Error(), "may have")]}, nil
	}
	return harness.ActionResult{Result: harness.ResultApplied}, nil
}

type keyedRig struct {
	*answerRig
	pane  *paneTmux
	eng   *keyedEngine
	field harness.Question
}

func (k keyedAsk) rig(t *testing.T) *keyedRig {
	t.Helper()
	r := &keyedRig{answerRig: newAnswerRig(t, "live"), pane: &paneTmux{screen: k.screen(t, 0), agent: k.agent}}
	step := 0
	r.pane.react = func(keys []string) string {
		if step++; step < len(k.screens) {
			return k.screen(t, step)
		}
		return "❯ "
	}
	r.field = harness.Question{ID: "0", Header: k.above, Prompt: k.prompt, AllowText: true}
	for _, l := range k.labels {
		r.field.Options = append(r.field.Options, harness.Choice{ID: l, Label: l})
	}
	if k.agent == "kimi" {
		for i, d := range []string{"Bold and attention-grabbing; good for high-contrast emphasis.", "Calming and natural; suggests growth, success, or eco themes.", "Trusted and professional; widely used in corporate and tech contexts."} {
			r.field.Options[i].Detail = d
		}
	}
	if k.agent == "vibe" {
		for i, d := range []string{"Relational, mature", "Embedded file", "Document store"} {
			r.field.Options[i].Detail = d
		}
	}
	apr := approval.New(approval.Config{Tmux: r.pane, Pub: quietPub{}})
	r.eng = &keyedEngine{apr: apr}
	r.eng.way, r.eng.found = engine.AnswerByKeys, true
	r.eng.q = engine.Question{Prompt: k.prompt, Options: r.field.Options, AllowText: true, Fields: []harness.Question{r.field}, FormAdapter: k.agent, First: "0", Print: "p1",
		Count: 1, Answerable: true, Open: true, At: askedAt}
	var choices []workspace.Choice
	for _, o := range r.field.Options {
		choices = append(choices, workspace.Choice{ID: o.ID, Label: o.Label, Detail: o.Detail})
	}
	yes := true
	choices = append(choices, workspace.Choice{ID: "text", Label: "Reply", AcceptsText: &yes})
	if err := r.db.RecordReading(t.Context(), store.Reading{ConversationID: "chat", Requests: []store.RequestUpdate{{RunNative: "u1", Native: "q1", Question: k.prompt,
		Action: workspace.Action{Kind: "question", Target: "shop"}, Choices: choices, Picks: k.labels, ResponseMode: "live", State: "open"}}}); err != nil {
		t.Fatal(err)
	}
	r.roster.set(Binding{terminal.Binding{Incarnation: answerProcess, ConversationID: "chat", Generation: "g", SessionID: answerSession, Agent: k.agent,
		Availability: "online", OpenRequests: []string{"q1"}}})
	r.svc.SetAnswers(apr, r.eng)
	r.request = r.find(t, "q1")
	return r
}

func TestAKeyedQuestionIsAnsweredOnce(t *testing.T) {
	for _, k := range keyedAsks {
		t.Run(k.screens[0], func(t *testing.T) {
			r := k.rig(t)
			if got := r.answer(t, "k1", k.pick); got.State != "accepted" {
				t.Fatalf("%+v", got)
			}
			wantTyped(t, r.pane.keys(), k.keys...)
			if got := r.receipt(t, "k1"); got.State != "accepted" {
				t.Fatalf("after the keys: %+v", got)
			}
			r.answer(t, "k1", k.pick)
			wantTyped(t, r.pane.keys(), k.keys...)
		})
	}
}

// Tries to have a key land on a question the person did not see.
func TestAKeyedAnswerThatMustNotGo(t *testing.T) {
	for _, k := range keyedAsks {
		screen := k.screen(t, 0)
		words := strings.Fields(k.prompt)
		last := words[len(words)-1]
		cases := map[string]string{
			"another question":      swap(t, screen, last, "zzz?"),
			"a question cut short":  swap(t, screen, last, "…"),
			"a choice worded anew":  swap(t, screen, k.labels[2], "Everything"),
			"the agent has gone on": "❯ ",
		}
		if k.above != "" {
			cases["another field"] = swap(t, screen, k.above, "Footer color")
		}
		for name, now := range cases {
			t.Run(k.screens[0]+"/"+name, func(t *testing.T) {
				r := k.rig(t)
				r.svc.beforeCall = func() { r.pane.show(now) }
				r.answer(t, "k1", k.pick)
				if got := r.receipt(t, "k1"); got.State != "withdrawn" {
					t.Fatalf("%+v", got)
				}
				wantTyped(t, r.pane.keys())
			})
		}
		t.Run(k.screens[0]+"/replaced under the same id", func(t *testing.T) {
			r := k.rig(t)
			r.svc.beforeCall = func() {
				r.eng.mu.Lock()
				r.eng.q.Print, r.eng.q.At = "p2", askedAt.Add(time.Second)
				r.eng.mu.Unlock()
			}
			r.answer(t, "k1", k.pick)
			if got := r.receipt(t, "k1"); got.State != "withdrawn" {
				t.Fatalf("%+v", got)
			}
			wantTyped(t, r.pane.keys())
		})
		t.Run(k.screens[0]+"/two devices", func(t *testing.T) {
			r := k.rig(t)
			var wg sync.WaitGroup
			for _, id := range []string{"a", "b"} {
				wg.Go(func() {
					q := r.request
					r.svc.Command(context.Background(), "owner", id, store.Answer{ConversationID: "chat", Generation: "g", RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev, ChoiceID: k.pick})
				})
			}
			wg.Wait()
			wantTyped(t, r.pane.keys(), k.keys...)
			if n := r.eng.sent(); n != 1 {
				t.Fatalf("%d answers went out", n)
			}
		})
	}
}
