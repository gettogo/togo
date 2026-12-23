package terminal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// claudeApproval is the approval Claude Code 2.1.319's recorded command
// dialog opens, with screen as what was read.
func claudeApproval(t *testing.T, screen string) (wire.Approval, detect.Prompt) {
	t.Helper()
	p, ok := detect.Detect(screen)
	if !ok {
		t.Fatal("no dialog")
	}
	exp := time.Unix(1000, 0)
	a := wire.Approval{RequestID: "r1", Agent: "claude", Source: wire.SourceScreen, Title: p.Title, Options: p.Options,
		Snippet: p.Snippet, Subject: p.Subject, ExpiresAt: &exp, Command: "touch a.txt"}
	if p.Subject != nil {
		d := p.Subject.Text
		a.Detail = &d
	}
	return a, p
}

func recordedClaude(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "detect", "testdata", "claude", "real-bash-wrapped-path.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func openOf(t *testing.T, a wire.Approval) store.OpenRequest {
	t.Helper()
	it := harness.Item{ID: "approval-r1", TurnID: "t", Kind: harness.KindApproval, At: time.Unix(1, 0),
		Approval: &harness.ApprovalBody{RequestID: "r1"}}
	r, ok := approvalRequest(it, a, true, nil, "/home/me/shop")
	if !ok {
		t.Fatal("no request")
	}
	u := r.updates[0]
	return store.OpenRequest{Native: u.Native, Question: u.Question, ResponseMode: u.ResponseMode, ExpiresAt: u.ExpiresAt,
		Action: u.Action, Choices: u.Choices}
}

// Claude Code's command dialog, its command shown whole, is answered from
// here; the rest says why not, and only the terminal answers what will
// not change.
func TestWhichClaudeDialogsAreTyped(t *testing.T) {
	screen := recordedClaude(t)
	a, _ := claudeApproval(t, screen)
	if why, _ := TypedOffer(a); why != "" {
		t.Fatalf("command dialog: %s", why)
	}
	if o := openOf(t, a); o.ResponseMode != "live" {
		t.Fatalf("mode %s", o.ResponseMode)
	}

	if o := openOf(t, a); o.Action.Command != "touch a.txt" {
		t.Fatalf("the request shows %q", o.Action.Command)
	}

	// The screen shows more than the command named: it could stand for
	// another, so only the terminal answers it.
	long, _ := claudeApproval(t, strings.Replace(screen, "\n touch a.txt\n", "\n touch a.txt\n rm -rf ~/work\n", 1))
	if why, lasting := TypedOffer(long); why != typedPart || !lasting {
		t.Fatalf("two lines: %q %v", why, lasting)
	}
	if o := openOf(t, long); o.ResponseMode != terminalOnly {
		t.Fatalf("two lines mode %s", o.ResponseMode)
	}
	unnamed := a
	unnamed.Command = ""
	if why, lasting := TypedOffer(unnamed); why != typedUnknown || lasting {
		t.Fatalf("no command named: %q %v", why, lasting)
	}
	if o := openOf(t, unnamed); o.Action.Command != "touch a.txt" || o.ResponseMode != terminalOnly {
		t.Fatalf("no command named: %+v", o)
	}

	b, err := os.ReadFile(filepath.Join("..", "..", "detect", "testdata", "claude", "plan-approval.txt"))
	if err != nil {
		t.Fatal(err)
	}
	plan, _ := claudeApproval(t, string(b))
	if why, lasting := TypedOffer(plan); why != typedPlan || !lasting {
		t.Fatalf("plan: %q %v", why, lasting)
	}

	restored := a
	restored.Snippet = ""
	if why, lasting := TypedOffer(restored); why != typedUnread || lasting {
		t.Fatalf("restored: %q %v", why, lasting)
	}
	other := a
	other.Agent = "codex"
	if why, lasting := TypedOffer(other); why != typedNotYet || lasting {
		t.Fatalf("another agent: %q %v", why, lasting)
	}
}

// The approval must still ask what the record holds, expiry included.
func TestSameApprovalComparesTheWholeRequest(t *testing.T) {
	a, _ := claudeApproval(t, recordedClaude(t))
	o := openOf(t, a)
	if !SameApproval(o, a) {
		t.Fatal("the same approval differs")
	}
	renewed := a
	later := a.ExpiresAt.Add(time.Minute)
	renewed.ExpiresAt = &later
	relabelled := a
	relabelled.Options = append([]wire.Option(nil), a.Options...)
	relabelled.Options[1].Label = "Yes, and always allow everything"
	other := a
	other.Command = "touch a.txt && rm -rf build"
	for name, b := range map[string]wire.Approval{"renewed": renewed, "relabelled": relabelled, "another command": other} {
		if SameApproval(o, b) {
			t.Fatalf("%s taken for the same", name)
		}
	}
}

// The screen must show the command whole and the same choices.
func TestShowsAskedReadsTheScreen(t *testing.T) {
	screen := recordedClaude(t)
	a, p := claudeApproval(t, screen)
	o := openOf(t, a)
	if !ShowsAsked("claude", o, p, screen) {
		t.Fatal("the recorded screen does not show its request")
	}
	for name, s := range map[string]string{
		"another command": strings.ReplaceAll(screen, "touch a.txt", "rm -rf build"),
		"two lines":       strings.Replace(screen, "\n touch a.txt\n", "\n touch a.txt\n rm -rf ~/work\n", 1),
		"other choices":   strings.Replace(screen, "4. No", "4. No, and stop", 1),
	} {
		q, ok := detect.Detect(s)
		if ok && ShowsAsked("claude", o, q, s) {
			t.Fatalf("%s shown as the request", name)
		}
	}
}

// Recorded dialogs of wrapped and several-line commands: answered from
// here when the screen can stand for the named command alone, and only in
// the terminal when a line break could be a newline as well.
func TestWrappedClaudeDialogs(t *testing.T) {
	dir := filepath.Join("..", "..", "detect", "testdata", "claude", "wrapped")
	for name, typed := range map[string]bool{"e1": true, "path40": true, "multi60": true, "wrap40": false, "hd": false} {
		b, err := os.ReadFile(filepath.Join(dir, name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		c, err := os.ReadFile(filepath.Join(dir, name+".cmd"))
		if err != nil {
			t.Fatal(err)
		}
		a, p := claudeApproval(t, string(b))
		a.Command = string(c)
		why, lasting := TypedOffer(a)
		if typed != (why == "") || (!typed && (why != typedPart || !lasting)) {
			t.Fatalf("%s: %q %v", name, why, lasting)
		}
		if typed && !ShowsAsked("claude", openOf(t, a), p, string(b)) {
			t.Fatalf("%s: the screen does not show its request", name)
		}
	}
}

// Recorded file dialogs: an edit with its drawn change is answered from
// here and its request shows the change; one without, and a plan, are not.
func TestClaudeFileDialogs(t *testing.T) {
	dir := filepath.Join("..", "..", "detect", "testdata", "claude", "edits")
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(dir, name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	screen := read("ed1")
	a, p := claudeApproval(t, screen)
	a.Command = ""
	if why, _ := TypedOffer(a); why != typedEdit {
		t.Fatalf("no change named: %q", why)
	}
	_, drawn, _ := detect.ClaudeChange(screen)
	a.Path, a.Change = "/work/proj/notes.txt", drawn
	if why, _ := TypedOffer(a); why != "" {
		t.Fatalf("change named: %q", why)
	}
	o := openOf(t, a)
	if o.Action.Kind != "file" || o.Action.Target != a.Path || !strings.HasSuffix(o.Question, drawn) {
		t.Fatalf("request %+v", o)
	}
	if !ShowsAsked("claude", o, p, screen) || ShowsAsked("claude", o, p, strings.Replace(screen, "+BETA", "+BETTER", 1)) {
		t.Fatal("the screen check")
	}
	plan, _ := claudeApproval(t, read("pl3"))
	if why, lasting := TypedOffer(plan); why != typedPlan || !lasting {
		t.Fatalf("plan: %q %v", why, lasting)
	}
}

// OMP's dialogs as recorded are answered in the terminal: a shell command
// drawn whole does not say its folder, one cut short is not known, and a
// file tool's shows part of it. The check of the command itself stands.
func TestOMPDialogs(t *testing.T) {
	for name, want := range map[string]string{"o1": typedOMPPlace, "o5": typedOMPPlace, "bash-cwd": typedOMPPlace, "o2": typedCut, "o3": typedCut, "o8": typedOMPTool, "o9": typedOMPTool} {
		b, err := os.ReadFile(filepath.Join("..", "..", "detect", "testdata", "omp", "v19", name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		a, p := claudeApproval(t, string(b))
		a.Agent, a.Command = "omp", ""
		if c, shown := detect.OMPCommand(string(b)); shown == detect.ShownWhole {
			a.Command = c
		}
		why, lasting := TypedOffer(a)
		if why != want || !lasting {
			t.Fatalf("%s: %q %v", name, why, lasting)
		}
		if want == typedOMPPlace && (!ShowsAsked("omp", openOf(t, a), p, string(b)) || ShowsAsked("claude", openOf(t, a), p, string(b))) {
			t.Fatalf("%s: the screen check", name)
		}
	}
}

// A question of OMP's is offered only when at least one of its choices
// could be proved on the screen; the rest say so instead of being refused
// once they are answered.
func TestOnlyOMPQuestionsThatCanBeProvedAreOffered(t *testing.T) {
	yes, long := true, strings.Repeat("word ", 40)
	form := func(labels ...string) harness.Question {
		q := harness.Question{ID: "a", Prompt: "Which?", AllowText: true, Required: &yes}
		for _, l := range labels {
			q.Options = append(q.Options, harness.Choice{ID: l, Label: l})
		}
		return q
	}
	list := func(labels ...string) harness.Question { q := form(labels...); q.Required = nil; return q }
	with := func(q harness.Question, change func(*harness.Question)) harness.Question { change(&q); return q }
	for name, c := range map[string]struct {
		q    harness.Question
		want bool
	}{
		"a form":                           {form("Red", "Blue"), true},
		"a list":                           {list("Red", "Blue"), true},
		"cyrillic":                         {form("Да", "Нет"), true},
		"one choice folds alone":           {form("Delete the build folder now", "Delete the build folder later", "No"), false},
		"wide choices in a list":           {list("红", "绿", "蓝"), true},
		"wide choices":                     {form("红", "绿", "蓝"), false},
		"one wide choice":                  {form("Red", "绿"), false},
		"all fold alike":                   {form("Delete the build folder now", "Delete the build folder later"), false},
		"its own Other":                    {with(form("Red", "Other"), func(q *harness.Question) { q.AllowText = false }), false},
		"a form's question cut":            {with(form("Red", "Blue"), func(q *harness.Question) { q.Prompt = long[:harness.MaxTitle-1] + "…" }), false},
		"a choice cut":                     {list("Red", long[:harness.MaxTitle-1]+"…"), false},
		"a list's question of two lines":   {with(list("Red", "Blue"), func(q *harness.Question) { q.Prompt = "One.\nTwo?" }), false},
		"a list's choice OMP marks itself": {list("Red (Recommended)", "Blue"), false},
	} {
		it := harness.Item{ID: "ask-1", TurnID: "t", Kind: harness.KindQuestion, Question: &harness.QuestionBody{Questions: []harness.Question{c.q}}}
		r, ok := keysRequest("omp", it, "")
		if got := r.unanswerable == "" && r.updates[0].ResponseMode == "live"; !ok || got != c.want {
			t.Errorf("%s: offered %v, %q", name, got, r.unanswerable)
		}
	}
}
