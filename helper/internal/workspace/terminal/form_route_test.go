package terminal

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

func formValues(adapter string, f *workspace.Form, answers []workspace.FieldAnswer) (map[string][]string, bool) {
	reply := FormValues(adapter, f, answers)
	return reply.Values, reply.Refuse == ""
}

func TestFormRoutesKeepTheWholeAnswer(t *testing.T) {
	const text = "  more\n\twords  "
	for _, adapter := range []string{"claude", "codex", "opencode", "kilo", "opencode2"} {
		t.Run(adapter, func(t *testing.T) {
			first, second := "q1", "q2"
			if adapter == "opencode" || adapter == "kilo" {
				first, second = "0", "1"
			}
			multi := adapter != "codex"
			if adapter == "opencode2" {
				first += "[]"
			}
			option := "Blue"
			if adapter == "claude" {
				option = "opt1"
			}
			f := &workspace.Form{Questions: []harness.Question{
				{ID: first, Prompt: "Colour?", Multi: multi, AllowText: true, Options: []harness.Choice{{ID: option, Label: "Blue"}}},
				{ID: second, Prompt: "Notes?", AllowText: true},
			}}
			answers := []workspace.FieldAnswer{{QuestionID: first, OptionIDs: []string{option}}, {QuestionID: second, Text: text}}
			want := map[string][]string{first: {option}, second: {text}}
			if multi {
				answers[0].Text = "green"
				want[first] = append(want[first], "green")
			}
			got, ok := formValues(adapter, f, answers)
			if !ok || !reflect.DeepEqual(got, want) {
				t.Fatal("changed the answer or dropped a question")
			}
			got[first][0] = "changed"
			if answers[0].OptionIDs[0] != option {
				t.Fatal("the action aliases the frozen answer")
			}
			for _, bad := range [][]workspace.FieldAnswer{
				answers[:1], {answers[1], answers[0]}, {answers[0], answers[0]},
				{{QuestionID: first, Text: option}, answers[1]},
				{{QuestionID: first, OptionIDs: []string{"unknown"}}, answers[1]},
			} {
				if got, ok := formValues(adapter, f, bad); ok || got != nil {
					t.Fatal("accepted part of an invalid submission")
				}
			}
			f.Questions[1].Secret = true
			if FormAvailable(adapter, f) {
				t.Fatal("a secret did not block the entire submission")
			}
		})
	}
}

func TestFormRoutesRejectLossyScalarText(t *testing.T) {
	for _, adapter := range []string{"claude", "codex", "opencode", "kilo", "opencode2"} {
		t.Run(adapter, func(t *testing.T) {
			q := harness.Question{ID: "0", Prompt: "Which?", AllowText: true,
				Options: []harness.Choice{{ID: "opt1", Label: "Blue"}}}
			f := &workspace.Form{Questions: []harness.Question{q}}
			for text, want := range map[string]bool{
				"opt1": false, "Blue": adapter != "claude", " Blue ": adapter != "claude",
				"\t ": adapter == "opencode" || adapter == "kilo" || adapter == "opencode2", " text ": true,
			} {
				got, ok := formValues(adapter, f, []workspace.FieldAnswer{{QuestionID: "0", Text: text}})
				if ok != want || ok && !reflect.DeepEqual(got["0"], []string{text}) || !ok && got != nil {
					t.Fatal("custom text changed or was mistaken for a pick")
				}
			}
		})
	}
}

func TestFormRouteClaudeKeepsCommasInLabelsAndWords(t *testing.T) {
	f := &workspace.Form{Questions: []harness.Question{{
		ID: "q1", Prompt: "Colours?", AllowText: true, Multi: true,
		Options: []harness.Choice{{ID: "opt1", Label: "Blue"}, {ID: "opt2", Label: "Green"}},
	}}}
	for _, text := range []string{"opt1", "Green", " Green "} {
		if got, ok := formValues("claude", f, []workspace.FieldAnswer{{QuestionID: "q1", Text: text}}); ok || got != nil {
			t.Fatal("ambiguous typed selection reached the hook")
		}
	}
	f.Questions[0].Options[0].Label = "Yes, and do not ask again"
	for _, a := range []workspace.FieldAnswer{
		{QuestionID: "q1", OptionIDs: []string{"opt1"}},
		{QuestionID: "q1", OptionIDs: []string{"opt2"}, Text: "yes, but only the tests"},
		{QuestionID: "q1", Text: "Blue, Green"},
	} {
		reply := FormValues("claude", f, []workspace.FieldAnswer{a})
		if reply.Refuse != "" || !reply.HookProofOnly || reply.Values["q1"] == nil {
			t.Fatal("a comma should weaken proof only")
		}
	}
}

func TestFormRoutesRefuseUnrepresentableDefinitions(t *testing.T) {
	q := harness.Question{ID: "0", Prompt: "One?", AllowText: true}
	second := harness.Question{ID: "1", Prompt: "Two?", AllowText: true}
	many := func(n int) []harness.Question {
		var qs []harness.Question
		for i := range n {
			qs = append(qs, harness.Question{ID: strconv.Itoa(i), Prompt: strconv.Itoa(i), AllowText: true})
		}
		return qs
	}
	for adapter, limit := range map[string]int{"claude": wire.MaxQuestions, "opencode": engine.MaxSlots} {
		if !FormAvailable(adapter, &workspace.Form{Questions: many(limit)}) ||
			FormAvailable(adapter, &workspace.Form{Questions: many(limit + 1)}) {
			t.Fatalf("%s accepted the wrong number of questions", adapter)
		}
	}
	optional := false
	for _, tc := range []struct {
		name, adapter string
		qs            []harness.Question
	}{
		{"empty", "codex", nil},
		{"keys", "pi", []harness.Question{q}},
		{"no input", "opencode2", []harness.Question{{ID: "x"}}},
		{"duplicate id", "codex", []harness.Question{q, q}},
		{"duplicate prompt", "claude", []harness.Question{q, {ID: "1", Prompt: q.Prompt, AllowText: true}}},
		{"long prompt", "claude", []harness.Question{{ID: "q", Prompt: strings.Repeat("x", wire.MaxQuestionPrompt+1), AllowText: true}}},
		{"duplicate labels", "claude", []harness.Question{{ID: "q", Prompt: "Which?", AllowText: true,
			Options: []harness.Choice{{ID: "a", Label: "Blue"}, {ID: "b", Label: "Blue"}}}}},
		{"missing slot", "opencode", []harness.Question{second}},
		{"slot spelling", "opencode", []harness.Question{{ID: "00", AllowText: true}}},
		{"optional slot", "opencode", []harness.Question{{ID: "0", AllowText: true, Required: &optional}}},
		{"same property", "opencode2", []harness.Question{q, {ID: "0[]", Multi: true, AllowText: true}}},
		{"bad property", "opencode2", []harness.Question{{ID: "foo.bar[]!", AllowText: true}}},
		{"bare list", "opencode2", []harness.Question{{ID: "x", Multi: true, AllowText: true}}},
		{"single list", "opencode2", []harness.Question{{ID: "x[]", AllowText: true}}},
		{"boolean coercion", "opencode2", []harness.Question{{ID: "x!", Options: []harness.Choice{{ID: "yes"}, {ID: "no"}}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if FormAvailable(tc.adapter, &workspace.Form{Questions: tc.qs}) {
				t.Fatal("offered an unrepresentable form")
			}
		})
	}
}

func TestFormRouteOmitsUnansweredFieldsAndInactiveBranches(t *testing.T) {
	optional := false
	f := &workspace.Form{Questions: []harness.Question{
		{ID: "more!", Options: []harness.Choice{{ID: "true", Label: "Yes"}, {ID: "false", Label: "No"}}, Required: &optional},
		{ID: "colour", AllowText: true, When: &harness.QuestionWhen{Question: "more!", Equals: []string{"true"}}},
		{ID: "note", AllowText: true, Required: &optional, Default: []string{"hello"}},
	}}
	for _, tc := range []struct {
		answers []workspace.FieldAnswer
		want    map[string][]string
	}{
		{[]workspace.FieldAnswer{}, map[string][]string{}},
		{[]workspace.FieldAnswer{{QuestionID: "more!", OptionIDs: []string{"false"}}}, map[string][]string{"more!": {"false"}}},
		{[]workspace.FieldAnswer{{QuestionID: "more!", OptionIDs: []string{"true"}}, {QuestionID: "colour", Text: "teal"}},
			map[string][]string{"more!": {"true"}, "colour": {"teal"}}},
		{[]workspace.FieldAnswer{{QuestionID: "more!", OptionIDs: []string{"true"}}}, nil},
		{[]workspace.FieldAnswer{{QuestionID: "colour", Text: "teal"}}, nil},
	} {
		got, ok := formValues("opencode2", f, tc.answers)
		if ok != (tc.want != nil) || !reflect.DeepEqual(got, tc.want) {
			t.Fatal("changed optional or conditional answers")
		}
	}
}

func TestFormRouteNumberMustRoundTrip(t *testing.T) {
	f := &workspace.Form{Questions: []harness.Question{{ID: "size#", AllowText: true}}}
	for text, want := range map[string]bool{
		"1.25": true, "-42": true, "0": true, "1.250": false, " 1": false,
		"NaN": false, "Inf": false, "9007199254740993": false,
	} {
		got, ok := formValues("opencode2", f, []workspace.FieldAnswer{{QuestionID: "size#", Text: text}})
		if ok != want || ok && !reflect.DeepEqual(got["size#"], []string{text}) {
			t.Fatal("numeric answer could change in transit")
		}
	}
}
