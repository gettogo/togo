package engine

import (
	"os"
	"slices"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
)

// The agent's record and the dialog in the terminal have the same choices
// whatever they ask about. Allow goes only to a dialog that shows the very
// command the record names, which is the one the person was shown.
func TestAnAllowNeedsTheCommandOnScreen(t *testing.T) {
	const id = "s_samecmd01"
	request := func(rid string, i *wire.Inspection) wire.Approval {
		return wire.Approval{RequestID: rid, SessionID: ptrStr(id), Source: wire.SourceScreen, Title: "Goose would like to call the above tool, do you allow?", Inspection: i,
			Options: []wire.Option{{N: 1, Label: "Allow"}, {N: 2, Label: "Deny"}}}
	}
	dialog := func(c string) *wire.Inspection { return inspection.New(wire.SubjectCommand, c, wire.SourceDialog) }
	screen := func(c string) *wire.Inspection { return inspection.New(wire.SubjectCommand, c, wire.SourceScreen) }
	cut := screen("make test")
	cut.OmittedBytes, cut.OmittedUnknown = 1, true
	for name, tc := range map[string]struct {
		pending     []wire.Approval
		allow, deny string // what goes out
		why         string // of a refused allow
	}{
		"the same":          {[]wire.Approval{request("a", dialog("make test"))}, "a option:1", "a option:2", ""},
		"another":           {[]wire.Approval{request("a", dialog("make"))}, "", "", otherAsked},
		"same on screen":    {[]wire.Approval{request("a", screen("make test"))}, "a option:1", "a option:2", ""},
		"another on screen": {[]wire.Approval{request("a", screen("make  test"))}, "", "", otherAsked},
		"only a case":       {[]wire.Approval{request("a", dialog("make Test"))}, "", "", otherAsked},
		"labels alone":      {[]wire.Approval{request("a", nil)}, "", "a option:2", inspection.NotWhole},
		"the question":      {[]wire.Approval{request("a", inspection.New(wire.SubjectText, "Goose would like", wire.SourceScreen))}, "", "a option:2", inspection.NotWhole},
		"cut":               {[]wire.Approval{request("a", cut)}, "", "a option:2", inspection.NotWhole},
		"another, then it":  {[]wire.Approval{request("a", dialog("make")), request("b", dialog("make test"))}, "b option:1", "b option:2", ""},
	} {
		t.Run(name, func(t *testing.T) {
			for _, chosen := range []string{"Allow", "Deny"} {
				q := &harness.QuestionBody{Inspection: inspection.New(wire.SubjectCommand, "make test", wire.SourceHook), Approve: "Allow", Deny: "Deny",
					Questions: []harness.Question{{ID: "0", Prompt: "Allow shell: make test?", Options: []harness.Choice{{ID: "Allow", Label: "Allow"}, {ID: "Deny", Label: "Deny"}}}}}
				ap := &fakeApprovals{pending: slices.Clone(tc.pending)}
				e, s := questionEngine(t, id, ap)
				s.mu.Lock()
				s.publishLocked([]harness.Item{{ID: "confirm-1", Kind: harness.KindQuestion, Question: q}}, nil)
				linked := s.needs.request["confirm-1"]
				s.mu.Unlock()
				if tc.why == otherAsked && linked != "" {
					t.Errorf("shown as request %s", linked)
				}
				res, err := e.answerQuestion(t.Context(), s, "confirm-1", map[string][]string{"0": {chosen}})
				if err != nil {
					t.Fatal(err)
				}
				want := map[string]string{"Allow": tc.allow, "Deny": tc.deny}[chosen]
				var got string
				if len(ap.answers) > 0 {
					got = ap.answers[0]
				}
				if got != want || (res.Result == harness.ResultApplied) != (want != "") {
					t.Errorf("%s: sent %q, %+v", chosen, got, res)
				}
				if chosen == "Allow" && res.Message != tc.why {
					t.Errorf("why: %q", res.Message)
				}
				e.Forget(id)
			}
		})
	}
}

// A permission of a tool that runs no command goes to the dialog that asks
// about that tool, as far as the dialog says which, and to no command's.
func TestAnAllowForAToolGoesToItsDialog(t *testing.T) {
	const id = "s_sametool1"
	const goose = "Goose would like to call the above tool, do you allow?"
	call := func(tool string) string {
		return "  Tool approval request\n    {\n      \"tool_name\": \"" + tool + "\",\n      \"arguments\": {}\n    }\n◆  " + goose
	}
	cut := inspection.New(wire.SubjectText, goose, wire.SourceScreen)
	cut.OmittedBytes, cut.OmittedUnknown = 1, true
	for name, tc := range map[string]struct {
		title, snippet string
		inspection     *wire.Inspection
		sent           bool
	}{
		"its own":       {goose, call("write"), nil, true},
		"another tool":  {goose, call("deploy"), nil, false},
		"a command":     {goose, call("shell"), inspection.New(wire.SubjectCommand, "make", wire.SourceDialog), false},
		"another agent": {"Write this file?", "", inspection.New(wire.SubjectFile, "a.go", wire.SourceScreen), true},
	} {
		q := &harness.QuestionBody{NotCommand: "write", Approve: "Allow", Deny: "Deny",
			Questions: []harness.Question{{ID: "0", Prompt: "Allow write?", Options: []harness.Choice{{ID: "Allow", Label: "Allow"}, {ID: "Deny", Label: "Deny"}}}}}
		ap := &fakeApprovals{pending: []wire.Approval{{RequestID: "a", SessionID: ptrStr(id), Source: wire.SourceScreen, Title: tc.title, Snippet: tc.snippet, Inspection: tc.inspection,
			Options: []wire.Option{{N: 1, Label: "Allow"}, {N: 2, Label: "Deny"}}}}}
		e, s := questionEngine(t, id, ap)
		s.mu.Lock()
		s.publishLocked([]harness.Item{{ID: "confirm-1", Kind: harness.KindQuestion, Question: q}}, nil)
		s.mu.Unlock()
		res, err := e.answerQuestion(t.Context(), s, "confirm-1", map[string][]string{"0": {"Allow"}})
		if err != nil || (len(ap.answers) == 1) != tc.sent || !tc.sent && res.Message != otherAsked {
			t.Errorf("%s: sent %q, %+v, %v", name, ap.answers, res, err)
		}
		e.Forget(id)
	}
}

// Kimi offers the same four choices for a write and a command. The next
// dialog can already be on screen while the first item is still open.
func TestKimiWriteDoesNotApproveACommand(t *testing.T) {
	const id = "s_sametool2"
	raw, err := os.ReadFile("../../detect/testdata/kimi/real-run-command.txt")
	if err != nil {
		t.Fatal(err)
	}
	p, ok := detect.Detect(string(raw))
	if !ok || p.Subject == nil || len(p.Options) != 4 {
		t.Fatal("missing Kimi command")
	}
	a := wire.Approval{RequestID: "a", SessionID: ptrStr(id), Source: wire.SourceScreen, Title: p.Title,
		Options: p.Options, Snippet: p.Snippet, Inspection: inspection.New(p.Subject.Kind, p.Subject.Text, wire.SourceScreen)}
	qu := harness.Question{ID: "0", Prompt: "Write this file?"}
	for _, o := range p.Options {
		qu.Options = append(qu.Options, harness.Choice{ID: o.Label, Label: o.Label})
	}
	q := &harness.QuestionBody{NotCommand: "Write", Approve: "Approve once", Deny: "Reject", Questions: []harness.Question{qu}}
	ap := &fakeApprovals{pending: []wire.Approval{a}}
	e, s := questionEngine(t, id, ap)
	defer e.Forget(id)
	s.mu.Lock()
	s.publishLocked([]harness.Item{{ID: "confirm-1", Kind: harness.KindQuestion, Question: q}}, nil)
	linked := s.needs.request["confirm-1"]
	s.mu.Unlock()
	if linked != "" {
		t.Errorf("write linked to command %s", linked)
	}
	res, err := e.answerQuestion(t.Context(), s, "confirm-1", map[string][]string{"0": {"Approve once"}})
	if err != nil || len(ap.answers) > 0 || res.Reason != harness.ReasonChanged {
		t.Errorf("sent %q, %+v, %v", ap.answers, res, err)
	}
}
