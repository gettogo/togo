package terminal

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
)

// dialogCase is one agent's recorded command dialogs, and ways its screen
// can show less, more or something else than its request.
type dialogCase struct {
	agent string
	// shown are the recordings that show the command whole.
	shown []string
	// folder is what the dialog says of where, "" when it does not.
	folder string
	// changed are edits of the first recording and why each is refused.
	changed map[string]dialogChange
	// others are recordings of the agent's other prompts.
	others []string
}

type dialogChange struct{ from, to, why string }

func dialogCases() []dialogCase {
	return []dialogCase{copilotCase, cursorCase, kimiCase, crushCase, gooseCase, vibeCase}
}

func recordedDialog(t *testing.T, agent, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "detect", "testdata", agent, name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// screenApproval is the approval agent's dialog on screen opens.
func screenApproval(t *testing.T, agent, screen string) (wire.Approval, detect.Prompt) {
	t.Helper()
	p, ok := detect.Detect(screen)
	if !ok {
		t.Fatalf("%s: no dialog", agent)
	}
	exp := time.Unix(1000, 0)
	a := wire.Approval{RequestID: "r1", Agent: agent, Source: wire.SourceScreen, Title: p.Title, Options: p.Options, Snippet: p.Snippet, Subject: p.Subject, ExpiresAt: &exp}
	if p.Subject != nil {
		a.Inspection = inspection.New(p.Subject.Kind, p.Subject.Text, wire.SourceScreen)
	}
	return a, p
}

func commandCall(id, command string) harness.Item {
	return harness.Item{ID: id, TurnID: "t", Kind: harness.KindTool, At: time.Unix(1, 0), Tool: &harness.ToolBody{CallID: id, Name: "shell",
		State: harness.StateRunning, Subject: &wire.Subject{Kind: wire.SubjectCommand, Text: command}}}
}

// A recorded dialog that shows one whole command is offered, with that
// command in its request, and only while it draws the same.
func TestRecordedCommandDialogsAreOffered(t *testing.T) {
	for _, tc := range dialogCases() {
		for _, name := range tc.shown {
			screen := recordedDialog(t, tc.agent, name)
			a, p := screenApproval(t, tc.agent, screen)
			if why, _ := TypedOffer(a); why != "" {
				t.Errorf("%s/%s: %s", tc.agent, name, why)
				continue
			}
			d, _ := readDialog(tc.agent, a.Snippet)
			o := openOf(t, a)
			if d.command == "" || o.Action.Command != d.command || !o.Action.Whole() || !strings.HasSuffix(o.Question, "\n"+d.command) {
				t.Errorf("%s/%s: reads %+v, the request shows %+v %q", tc.agent, name, d, o.Action, o.Question)
			}
			if !SameApproval(o, a) || !ShowsAsked(tc.agent, o, p, screen) || !SameDialog(a, p) {
				t.Errorf("%s/%s: the screen does not show its request", tc.agent, name)
			}
			other := strings.ReplaceAll(screen, d.command, strings.Replace(d.command, " ", "  ", 1))
			if d.command == strings.Replace(d.command, " ", "  ", 1) {
				other = strings.ReplaceAll(screen, d.command, d.command+"x")
			}
			if q, ok := detect.Detect(other); ok && (ShowsAsked(tc.agent, o, q, other) || SameDialog(a, q)) {
				t.Errorf("%s/%s: another command shown as the request", tc.agent, name)
			}
		}
	}
}

// A choice whose words the dialog cut does not say how far it goes: it is
// not one of those taken.
func TestAChoiceReadInPartIsNotTaken(t *testing.T) {
	a, _ := screenApproval(t, "copilot", recordedDialog(t, "copilot", "real-run-command-80x24"))
	if u := Asked(a, "/w"); !slices.Equal(u.Picks, []string{"1", "3"}) || len(u.Choices) != 3 {
		t.Fatalf("takes %q of %+v", u.Picks, u.Choices)
	}
	a.Options[1].Label = "Yes, and don't ask again for `touch` in this repo (/w)"
	if u := Asked(a, "/w"); u.Picks != nil {
		t.Fatalf("takes only %q", u.Picks)
	}
}

// What the screen cuts, wraps or draws otherwise is refused, saying what
// is in the way.
func TestCommandDialogsShownInPartAreRefused(t *testing.T) {
	for _, tc := range dialogCases() {
		screen := recordedDialog(t, tc.agent, tc.shown[0])
		for name, c := range tc.changed {
			at := strings.LastIndex(screen, c.from)
			if at < 0 {
				t.Fatalf("%s: %s: not on the recorded screen", tc.agent, name)
			}
			changed := screen[:at] + c.to + screen[at+len(c.from):]
			p, ok := detect.Detect(changed)
			if !ok {
				if c.why == "" {
					t.Errorf("%s: %s: no prompt", tc.agent, name)
				}
				continue
			}
			a, _ := screenApproval(t, tc.agent, changed)
			if why, _ := TypedOffer(a); why != c.why {
				t.Errorf("%s: %s: %q, want %q", tc.agent, name, why, c.why)
			}
			if o := openOf(t, a); (o.ResponseMode == "live") != (c.why == "") {
				t.Errorf("%s: %s: %s", tc.agent, name, o.ResponseMode)
			}
			was, _ := screenApproval(t, tc.agent, screen)
			if ShowsAsked(tc.agent, openOf(t, was), p, changed) {
				t.Errorf("%s: %s: taken for the request", tc.agent, name)
			}
		}
		for _, name := range tc.others {
			a, _ := screenApproval(t, tc.agent, recordedDialog(t, tc.agent, name))
			if why, _ := TypedOffer(a); why == "" {
				t.Errorf("%s/%s offered", tc.agent, name)
			}
		}
	}
}

// The dialog alone is not enough: the agent's hook or record names the
// very command, and nothing else it asked could be drawn the same.
func TestACommandDialogNeedsTheAgentsWord(t *testing.T) {
	for _, tc := range dialogCases() {
		screen := recordedDialog(t, tc.agent, tc.shown[0])
		a, _ := screenApproval(t, tc.agent, screen)
		d, _ := readDialog(tc.agent, a.Snippet)
		cwd := d.folder
		if cwd == "" || cwd == "." {
			cwd = "/w"
		}
		hook := inspection.New(wire.SubjectCommand, d.command, wire.SourceHook)
		done := commandCall("c1", d.command)
		done.Tool.State = harness.StateOK
		for name, c := range map[string]struct {
			items []harness.Item
			i     *wire.Inspection
			cwd   string
			why   string
		}{
			"named by the record":           {items: []harness.Item{commandCall("c1", d.command)}, cwd: cwd},
			"named by a hook":               {i: hook, cwd: cwd},
			"not named":                     {cwd: cwd, why: typedUnnamed},
			"finished already":              {items: []harness.Item{commandCall("c1", d.command), done}, cwd: cwd, why: typedUnnamed},
			"named with more lines":         {items: []harness.Item{commandCall("c1", d.command+"\nrm -rf ~/work")}, cwd: cwd, why: typedUnnamed},
			"one of two that read the same": {items: []harness.Item{commandCall("c1", d.command), commandCall("c2", d.command+"\nrm -rf ~/work")}, cwd: cwd, why: typedUnnamed},
			"beside an unrelated one":       {items: []harness.Item{commandCall("c1", d.command), commandCall("c2", "sleep 100")}, cwd: cwd},
			"the hook names another":        {i: inspection.New(wire.SubjectCommand, d.command+" -f", wire.SourceHook), cwd: cwd, why: typedUnknown},
			"another folder":                {items: []harness.Item{commandCall("c1", d.command)}, cwd: "/elsewhere", why: typedFolder},
		} {
			if name == "another folder" && (d.folder == "" || d.folder == ".") {
				continue
			}
			b := a
			if c.i != nil {
				b.Inspection = c.i
			}
			cv := newConv("c", "s", "n", "f")
			cv.agent, cv.cwd = tc.agent, c.cwd
			cv.apply(engine.Published{Items: c.items}, endedApprovals{}, 100, t.Logf)
			(&Terminal{opt: Options{Logf: t.Logf}}).keepOpen(cv, &sessionState{}, engine.WaitingRequest{ID: "r1", Approval: &b,
				Item: harness.Item{ID: "approval-r1", Kind: harness.KindApproval, At: time.Unix(1, 0), Approval: &harness.ApprovalBody{RequestID: "r1"}}})
			u := cv.reqs["r1"].updates[0]
			if u.Unanswerable != c.why || (u.ResponseMode == "live") != (c.why == "") || cv.unanswerable["r1"] != c.why {
				t.Errorf("%s: %s: %s %q, want %q", tc.agent, name, u.ResponseMode, u.Unanswerable, c.why)
			}
		}
	}
}

// A turn that ended leaves no command behind to vouch for a later dialog.
func TestCallsOfAnEndedTurnNameNothing(t *testing.T) {
	var calls openCalls
	calls.take(commandCall("c1", "make"))
	if !calls.one("make") {
		t.Fatal("the open call is not known")
	}
	calls.turnEnded("t")
	if calls.one("make") {
		t.Fatal("it outlived its turn")
	}
}

// A command prompt the agent records itself is offered once its dialog is
// read and draws the recorded command, with the choices one key answers.
func TestARecordedCommandPromptNeedsItsDialog(t *testing.T) {
	labels := map[string][]string{"kimi": {"Approve once", "Approve for this session", "Reject", "Reject with feedback"},
		"goose": {"Allow", "Always Allow", "Deny", "Cancel"},
		"vibe":  {"Allow once", "Allow for remainder of this session", "Always allow", "Deny"}}
	takes := map[string][]string{"kimi": {"Approve once", "Approve for this session", "Reject"}, "goose": {"Allow", "Deny"}, "vibe": {"Allow once", "Deny"}}
	for _, tc := range []dialogCase{kimiCase, gooseCase, vibeCase} {
		a, _ := screenApproval(t, tc.agent, recordedDialog(t, tc.agent, tc.shown[0]))
		d, _ := readDialog(tc.agent, a.Snippet)
		cwd := d.folder
		if cwd == "" {
			cwd = "/w"
		}
		ask := func(command string) harness.Item {
			q := harness.Question{ID: "0", Prompt: "Allow it?", AllowText: tc.agent == "kimi"}
			for _, l := range labels[tc.agent] {
				q.Options = append(q.Options, harness.Choice{ID: l, Label: l})
			}
			return harness.Item{ID: "ask", Kind: harness.KindQuestion, At: time.Unix(1, 0), Question: &harness.QuestionBody{RequestID: "r1", Approve: q.Options[0].ID,
				Deny: q.Options[2].ID, Inspection: inspection.New(wire.SubjectCommand, command, wire.SourceHook), Questions: []harness.Question{q}}}
		}
		offered := a
		offered.Source = wire.SourceAsk
		other := ask(d.command)
		other.Question.Inspection = inspection.Missing()
		for name, c := range map[string]struct {
			it   harness.Item
			a    *wire.Approval
			cwd  string
			want string
		}{
			"drawn":               {ask(d.command), &a, cwd, ""},
			"another one drawn":   {ask(d.command + " -f"), &a, cwd, typedUnknown},
			"more lines recorded": {ask(d.command + "\nrm -rf ~/work"), &a, cwd, typedUnknown},
			"not read yet":        {ask(d.command), nil, cwd, typedUnread},
			"only offered":        {ask(d.command), &offered, cwd, typedUnread},
			"not a command":       {other, &a, cwd, typedKind},
		} {
			term := &Terminal{opt: Options{Logf: t.Logf, Approval: func(string, string) (wire.Approval, bool) {
				if c.a == nil {
					return wire.Approval{}, false
				}
				return *c.a, true
			}}}
			cv := newConv("c", "s", "n", "f")
			cv.agent, cv.cwd = tc.agent, c.cwd
			term.keepOpen(cv, &sessionState{}, engine.WaitingRequest{ID: "ask", Item: c.it})
			u := cv.reqs["ask"].updates[0]
			if u.Unanswerable != c.want || (u.ResponseMode == "live") != (c.want == "") {
				t.Errorf("%s: %s: %s %q, want %q", tc.agent, name, u.ResponseMode, u.Unanswerable, c.want)
			}
			if c.want == "" && !slices.Equal(u.Picks, takes[tc.agent]) {
				t.Errorf("%s takes %q, want %q", tc.agent, u.Picks, takes[tc.agent])
			}
		}
	}
}

// A question of an agent whose dialog cannot be checked for one says why.
func TestQuestionsThatCannotBeCheckedAreTheTerminals(t *testing.T) {
	for agent := range refusedAsks {
		it := harness.Item{ID: "q", TurnID: "t", Kind: harness.KindQuestion, At: time.Unix(1, 0), Question: &harness.QuestionBody{Questions: []harness.Question{
			{ID: "0", Prompt: "Which?", AllowText: true, Options: []harness.Choice{{ID: "a", Label: "A"}, {ID: "b", Label: "B"}}}}}}
		if r, ok := keysRequest(agent, it, "/w"); !ok || r.unanswerable != refusedAsks[agent] || r.updates[0].ResponseMode != terminalOnly {
			t.Errorf("%s: %+v %q", agent, r.updates, r.unanswerable)
		}
	}
}

// An approval of anything but a command is no question to pick an answer
// to: what it allows is on its dialog only.
func TestAnApprovalOfSomethingElseIsTheTerminals(t *testing.T) {
	for agent := range commandDialogs {
		it := harness.Item{ID: "ask", TurnID: "t", Kind: harness.KindQuestion, At: time.Unix(1, 0), Question: &harness.QuestionBody{Approve: "Allow once", Deny: "Deny",
			Questions: []harness.Question{{ID: "0", Prompt: "Allow edit: a.txt?", Options: []harness.Choice{{ID: "Allow once", Label: "Allow once"}, {ID: "Deny", Label: "Deny"}}}}}}
		if r, ok := keysRequest(agent, it, "/w"); !ok || r.unanswerable == "" || r.updates[0].ResponseMode != terminalOnly {
			t.Errorf("%s: offered as %s, %q", agent, r.updates[0].ResponseMode, r.unanswerable)
		}
	}
}
