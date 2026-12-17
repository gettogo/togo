package terminal

import (
	"reflect"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

func TestFormNeedsALiveRouteAndKeepsItsModeAtClosure(t *testing.T) {
	it := question("ask", "run")
	it.Question.Questions = append(it.Question.Questions, harness.Question{ID: "1", Prompt: "Which checks?", Options: []harness.Choice{{ID: "lint", Label: "Lint"}, {ID: "test", Label: "Test"}}, Multi: true})
	c := newConv("chat", "s", "chat", "file")
	term := &Terminal{opt: Options{Logf: t.Logf}}
	apply := func() { c.apply(engine.Published{Items: []harness.Item{it}}, nil, 100, t.Logf) }
	apply()
	if c.reqs[it.ID].open.ResponseMode != terminalOnly {
		t.Fatal("history alone enabled the reply")
	}
	live := engine.WaitingRequest{ID: it.ID, Item: it}
	for _, tc := range []struct{ adapter, mode string }{
		{"", "terminal"}, {"opencode", "live"}, {"", "terminal"}, {"opencode", "live"},
	} {
		live.FormAdapter = tc.adapter
		term.keepOpen(c, nil, live)
		if got := c.reqs[it.ID].open.ResponseMode; got != tc.mode || (c.unanswerable[it.ID] == "") != (tc.mode == "live") {
			t.Fatalf("route %q gave %q", tc.adapter, got)
		}
	}
	it.Question.Answered = map[string][]string{"0": {" text "}, "1": {"lint", "test"}}
	apply()
	r := c.reqs[it.ID]
	if !r.closed || len(r.updates) != 2 || r.updates[0].ResponseMode != "live" || r.updates[1].Decision != "answered" {
		t.Fatal("closing the hook replaced the ask")
	}
	want := []workspace.FieldAnswer{{QuestionID: "0", Text: " text "}, {QuestionID: "1", OptionIDs: []string{"lint", "test"}}}
	if !reflect.DeepEqual(r.updates[1].Answers, &want) {
		t.Fatal("lost the complete answer")
	}
}

func TestFormClosureNeedsUnambiguousEvidence(t *testing.T) {
	optional := false
	f := QuestionForm([]harness.Question{
		{ID: "a", Prompt: "Where?", Options: []harness.Choice{{ID: "desk", Label: "Desk"}}, AllowText: true},
		{ID: "b", Prompt: "Who?", AllowText: true, Required: &optional},
	})
	if f == nil {
		t.Fatal("missing form")
	}
	for name, observed := range map[string]map[string][]string{
		"missing optional": {"a": {"home"}},
		"unknown":          {"a": {"home"}, "b": {"you"}, "else": {"other"}},
		"label":            {"a": {"Desk"}, "b": {"you"}},
		"option or text":   {"a": {"desk"}, "b": {"you"}},
		"empty":            {"a": {"home"}, "b": {}},
	} {
		if observedAnswers(f, &harness.QuestionBody{Answered: observed}) != nil {
			t.Errorf("%s counted as proof", name)
		}
	}
}

func TestLoneReplyRequiresALiveRoute(t *testing.T) {
	it := question("ask", "run")
	c := newConv("chat", "s", "chat", "file")
	term := &Terminal{opt: Options{Logf: t.Logf}}
	live := engine.WaitingRequest{ID: it.ID, Item: it}
	for _, adapter := range []string{"", "claude", "", "codex", ""} {
		live.FormAdapter = adapter
		term.keepOpen(c, nil, live)
		open := c.reqs[it.ID].open
		if open.Form != nil || (open.ResponseMode == "live") != (adapter != "") || (c.unanswerable[it.ID] == "") != (adapter != "") {
			t.Fatalf("wrong scalar reply mode %q on route %q", open.ResponseMode, adapter)
		}
	}
}
