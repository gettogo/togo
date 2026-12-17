package terminal

import (
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// A source reading is atomic. Exercise the actual write and both wire
// projections, including an unrelated message after the question.
func recordQuestion(t *testing.T, it harness.Item) (*store.Store, store.RequestUpdate) {
	t.Helper()
	r, ok := questionRequest(it, "/home/shop")
	if !ok || len(r.updates) != 1 {
		t.Fatal("missing open request")
	}
	s := openStore(t, t.TempDir())
	t.Cleanup(func() { s.Close() })
	err := s.RecordReading(t.Context(), store.Reading{ConversationID: "c", Feed: "chat", Identity: "file", To: 2,
		Conversation: &store.ConversationUpdate{SessionID: "s", ProjectID: "p", Title: "Shop",
			Agent: "pi", Generation: "g", Route: "terminal", Availability: "online"},
		Runs:     []store.RunUpdate{{Native: it.TurnID, Phase: "waiting", StartedAt: t0}},
		Requests: r.updates,
		Messages: []store.SourceMessage{
			messageOf(it, it.ID, it.ID),
			{Key: "later", Author: "agent", State: "complete", Body: "Still working", RunNative: it.TurnID},
		}})
	if err != nil {
		t.Fatal(err)
	}
	return s, r.updates[0]
}

func TestMalformedQuestionKeepsTheReadingAndStaysInTheTerminal(t *testing.T) {
	first := harness.Question{ID: "q", Prompt: "Which?", Options: []harness.Choice{{ID: "x", Label: "X"}}}
	duplicate := first
	duplicate.Options = []harness.Choice{{ID: "x", Label: "X"}, {ID: "x", Label: "Y"}}
	long := harness.Question{ID: "next", Prompt: "Where?", Options: []harness.Choice{
		{ID: "y", Label: strings.Repeat("ø", harness.MaxTitle+1)},
	}}
	for _, tc := range []struct {
		name      string
		questions []harness.Question
	}{
		{"duplicate scalar options", []harness.Question{duplicate}},
		{"long scalar label", []harness.Question{long}},
		{"repeated question id", []harness.Question{first, first}},
		{"long later label", []harness.Question{first, long}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			it := question("ask", "run")
			it.Question.Questions = tc.questions
			s, u := recordQuestion(t, it)
			if u.Form != nil || u.ResponseMode != terminalOnly {
				t.Fatal("the malformed definition reached the store as a form or live choice")
			}
			for _, forms := range []bool{false, true} {
				p, err := s.Snapshot(t.Context(), store.SnapshotRequest{Forms: forms, Recent: 10})
				if err != nil {
					t.Fatal(err)
				}
				var q *workspace.Request
				var later bool
				for _, item := range decode(t, p.Items) {
					switch v := item.(type) {
					case *workspace.Request:
						q = v
					case *workspace.Message:
						later = later || v.Body != nil && *v.Body == "Still working"
					}
				}
				if !later || q == nil || q.Question != tc.questions[0].Prompt || q.State != "open" ||
					q.Form != nil || q.ResponseMode != terminalOnly || len(q.Choices) != 1 || q.Choices[0].ID != terminalChoice {
					t.Fatalf("forms=%t: lost the question, its safe fallback or the later message", forms)
				}
			}
		})
	}
}

func TestRecoverOpenComparesTheWholeForm(t *testing.T) {
	it := question("ask", "run")
	it.Question.Questions = []harness.Question{
		{ID: "where", Prompt: "Where?", Options: []harness.Choice{{ID: "local", Label: "Local"}}},
		{ID: "name", Prompt: "Name?", AllowText: true, Default: []string{},
			When: &harness.QuestionWhen{Question: "where", Equals: []string{"local"}}},
	}
	s, u := recordQuestion(t, it)
	if u.Form == nil || len(u.Form.Questions) != 2 || u.ResponseMode != terminalOnly {
		t.Fatal("the full form must be displayed even without a delivery route")
	}
	term := &Terminal{convs: map[string]*conv{}}
	if !term.recoverOpen(t.Context(), s, &sessionState{id: "s"}) || term.convs["c"] == nil || term.convs["c"].reqs["ask"] == nil {
		t.Fatal("the open form did not come back")
	}
	back := term.convs["c"].reqs["ask"].open
	if !sameRequest(back, u, "run") {
		t.Fatal("the recovery round trip changed the definition")
	}
	it.Question.Questions[1].When.Equals[0] = "remote"
	next, ok := questionRequest(it, "/home/shop")
	if !ok || next.updates[0].Form == nil || sameRequest(back, next.updates[0], "run") || !sameRequest(back, u, "run") {
		t.Fatal("changing a later condition must distinguish the new ask without changing the old one")
	}
}

func TestSingleFieldFormsRetainTheirDefinition(t *testing.T) {
	optional := false
	for _, tc := range []struct {
		name string
		set  func(*harness.Question)
	}{
		{"multiple selections", func(q *harness.Question) { q.Multi = true }},
		{"default", func(q *harness.Question) { q.Default = []string{"x"} }},
		{"optional", func(q *harness.Question) { q.Required = &optional }},
		{"option named text beside custom input", func(q *harness.Question) { q.Options[0].ID = textChoice }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			it := question("ask", "run")
			first := &it.Question.Questions[0]
			first.Options = []harness.Choice{{ID: "x", Label: "X", Detail: "Option detail"}}
			tc.set(first)
			r, ok := questionRequest(it, "")
			if !ok || r.updates[0].Form == nil || r.updates[0].Form.Questions[0].Options[0].Detail != "Option detail" {
				t.Fatal("the request lost its full definition")
			}
		})
	}
}

func TestTerminalFormWithSecretLeavesNoValuesOnEitherProjection(t *testing.T) {
	it := question("ask", "run")
	it.Question.Questions = []harness.Question{
		{ID: "one", Prompt: "First?", Secret: true, AllowText: true, Options: []harness.Choice{{ID: "private", Label: "Private option"}}},
		{ID: "two", Prompt: "Second?", AllowText: true, Default: []string{"private default"}},
	}
	s, u := recordQuestion(t, it)
	if u.ResponseMode != terminalOnly || !u.Form.Secret() || len(u.Form.Questions[0].Options) != 0 ||
		len(u.Form.Questions[1].Default) != 0 || len(u.Choices) != 1 || u.Choices[0].ID != terminalChoice {
		t.Fatal("a private field exposed an option, a default or an answer route")
	}
	if len(it.Question.Questions[0].Options) != 1 || len(it.Question.Questions[1].Default) != 1 {
		t.Fatal("conversion changed the source")
	}
	for _, forms := range []bool{false, true} {
		p, err := s.Snapshot(t.Context(), store.SnapshotRequest{Forms: forms, Recent: 10})
		if err != nil {
			t.Fatal(err)
		}
		var seen bool
		for _, v := range decode(t, p.Items) {
			if q, ok := v.(*workspace.Request); ok {
				seen = true
				if q.ResponseMode != terminalOnly || q.Form.Secret() != forms ||
					!forms && (len(q.Choices) != 1 || q.Choices[0].ID != terminalChoice) {
					t.Fatalf("forms=%t: unsafe private question projection", forms)
				}
			}
		}
		if !seen {
			t.Fatal("lost the private question")
		}
	}
}
