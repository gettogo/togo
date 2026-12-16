package engine

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// The pin's promise: a sign-in answer is taken up through the field it
// was pinned to — title, label, the field's place in the box, whether
// the field hides its text, and the menu it belongs to — and the pane
// sees Enter only while all of it holds. The screens are the recorded
// sign-in screens of internal/detect/testdata/signin, read by the
// reader the product uses.

// signInRecordings is every recorded sign-in screen.
var signInRecordings = []struct{ agent, file string }{
	{"amp", "real-amp-login.txt"},
	{"auggie", "real-auggie-login.txt"},
	{"claude", "real-claude-auth-login.txt"},
	{"codex", "real-codex-login.txt"},
	{"copilot", "real-copilot-login.txt"},
	{"crush (code)", "real-crush-hyper-code.txt"},
	{"crush (ready)", "real-crush-ready.txt"},
	{"cursor", "real-cursor-login.txt"},
	{"droid", "real-droid-login-menu.txt"},
	{"kilo", "real-kilo-provider.txt"},
	{"kimi", "real-kimi-login.txt"},
	{"omp", "real-omp-login-provider.txt"},
	{"opencode (key)", "real-opencode-api-key.txt"},
	{"opencode (method)", "real-opencode-login-method.txt"},
	{"pi", "real-pi-login-method.txt"},
}

// signInRecording loads a recorded sign-in screen with the title the
// detect record gave it.
func signInRecording(t *testing.T, file string) (screen, title string) {
	t.Helper()
	raw, err := os.ReadFile("../../detect/testdata/signin/" + file)
	if err != nil {
		t.Fatal(err)
	}
	var rec struct{ Title string }
	if side, err := os.ReadFile("../../detect/testdata/signin/" + strings.TrimSuffix(file, ".txt") + ".json"); err == nil {
		_ = json.Unmarshal(side, &rec)
	}
	return string(raw), rec.Title
}

// pinRig is one session on a pane that shows the steps in order: the
// engine reads the screen once per check, so a test steps the screen by
// counting reads. The last step is what the pane keeps showing.
type pinRig struct {
	e     *Engine
	pane  *fakePane
	id    string
	mu    sync.Mutex
	steps []string
	n     int
}

func newPinRig(t *testing.T, id string, steps ...string) *pinRig {
	e, pane := newFake(t, id, "1.2.3")
	r := &pinRig{e: e, pane: pane, id: id, steps: steps}
	r.e.cfg.StyledScreen = func(context.Context, string) (string, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		s := r.steps[min(r.n, len(r.steps)-1)]
		r.n++
		return s, nil
	}
	// The pane's own screen: where the cursor stands, the screen the
	// last read returned. It is not another read.
	r.e.cfg.Screen = func(context.Context, string) (string, error) { return r.current(), nil }
	r.e.cfg.Cursor = func(context.Context, string) (int, int, bool, error) {
		return findCursor(r.current())
	}
	return r
}

// current is the screen the last read returned.
func (r *pinRig) current() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.n == 0 {
		return r.steps[0]
	}
	return r.steps[min(r.n-1, len(r.steps)-1)]
}

// findCursor is the pane's cursor: the field's own line, under a box's
// label. A marked box draws its cursor in the field and needs none.
func findCursor(screen string) (int, int, bool, error) {
	lines := strings.Split(screen, "\n")
	for y, line := range lines {
		trimmed := strings.TrimSpace(strings.Trim(line, "│┃ ─"))
		if promptLabelLine.MatchString(trimmed) {
			return 8, y, true, nil
		}
	}
	return 0, 0, false, nil
}

var promptLabelLine = regexp.MustCompile(`^([A-Z][A-Za-z ]{0,18}):`)

// signInBox draws a sign-in box in the style a recorded screen draws:
// the field under its label, or after a "> " mark. The field is drawn
// empty, or holding content.
func signInBox(title, label, content string, marked bool) string {
	return strings.Join([]string{
		"╭─ " + title + " ──────────╮",
		"│                          │",
		signInField(label, content, marked),
		"│                          │",
		"│ ⏎ submit  ⎋ cancel …      │",
		"╰──────────────────────────╯",
	}, "\n")
}

// signInBoxMoved is the same box with the field one row further down.
func signInBoxMoved(title, label, content string, marked bool) string {
	return strings.Join([]string{
		"╭─ " + title + " ──────────╮",
		"│                          │",
		"│                          │",
		signInField(label, content, marked),
		"│                          │",
		"│ ⏎ submit  ⎋ cancel …      │",
		"╰──────────────────────────╯",
	}, "\n")
}

// signInBoxNoField is the same box with the field gone.
func signInBoxNoField(title string) string {
	return strings.Join([]string{
		"╭─ " + title + " ──────────╮",
		"│                          │",
		"│                          │",
		"│                          │",
		"│ ⏎ submit  ⎋ cancel …      │",
		"╰──────────────────────────╯",
	}, "\n")
}

func signInField(label, content string, marked bool) string {
	if marked {
		return "│ > " + content + "\x1b[7m \x1b[0m"
	}
	return "│ " + label + ": " + content
}

// takeSignIn reads the prompt the pane shows, opens it and answers the
// entry through the field: the taker path a sign-in screen takes.
func takeSignIn(t *testing.T, r *pinRig, entry string) (harness.ActionResult, []string, []string) {
	t.Helper()
	ctx := context.Background()
	s, err := r.e.served(ctx, r.id)
	if err != nil {
		t.Fatal(err)
	}
	p, is := r.e.readPrompt(ctx, s)
	if !is || !p.Empty {
		t.Fatalf("the box is not an empty prompt field: %+v, %v", p, is)
	}
	r.e.openPrompt(withMenuConv(ctx, s), s, p.Title, p)
	res, err := r.e.answerPrompt(ctx, s, r.e.menus[r.id], entry)
	if err != nil {
		t.Fatal(err)
	}
	r.pane.mu.Lock()
	typed, keys := r.pane.typed, r.pane.keys
	r.pane.mu.Unlock()
	return res, typed, keys
}

// A recorded sign-in screen is taken up only through its own field: a
// screen that reads as a prompt is opened and answered through the
// field; one that does not — a prose confirm, a list, a panel — takes
// nothing, the taker path leaving it alone.
func TestARecordedSignInIsTakenUpOnlyThroughItsOwnField(t *testing.T) {
	for _, rec := range signInRecordings {
		t.Run(rec.agent, func(t *testing.T) {
			screen, title := signInRecording(t, rec.file)
			r := newPinRig(t, "1.2.3", screen)
			ctx := context.Background()
			s, err := r.e.served(ctx, r.id)
			if err != nil {
				t.Fatal(err)
			}
			p, is := r.e.readPrompt(ctx, s)
			if !is || !p.Empty {
				// Not a field: the taker path must take nothing from it.
				t.Logf("record title %q: not a field", title)
				_, err := r.e.Act(ctx, harness.ActionRequest{Session: r.id, Action: "terminal.attach"})
				if err != nil {
					t.Fatal(err)
				}
				r.pane.mu.Lock()
				typed, keys := len(r.pane.typed), len(r.pane.keys)
				r.pane.mu.Unlock()
				if typed != 0 || keys != 0 {
					t.Errorf("the taker took the entry from a screen that is not a field: %d typed, %d keys", typed, keys)
				}
				return
			}
			// A field: taken up through its own field.
			t.Logf("record title %q: a field", title)
			r.e.openPrompt(withMenuConv(ctx, s), s, p.Title, p)
			if _, err := r.e.answerPrompt(ctx, s, r.e.menus[r.id], "neutral-entry 73"); err != nil {
				t.Fatal(err)
			}
			r.pane.mu.Lock()
			typed := len(r.pane.typed)
			r.pane.mu.Unlock()
			if typed != 1 {
				t.Errorf("the entry was typed %d times, want once", typed)
			}
		})
	}
}

// The label changed after the pin was set: the answer is refused. Only
// a box with a label of its own can change one: Claude's recorded
// screen draws its field after a "> " mark, the box's title being its
// label.
func TestSignInRefusesWhenTheLabelChanged(t *testing.T) {
	const title = "Connect an integration"
	box := signInBox(title, "Code", "", false)
	renamed := signInBox(title, "Name", "", false)
	r := newPinRig(t, "1.2.3", box, renamed)
	res, typed, _ := takeSignIn(t, r, "neutral-entry 73")
	if len(typed) != 0 {
		t.Errorf("the wrong field took the entry: %d typed, want none", len(typed))
	}
	if res.Result == harness.ResultApplied {
		t.Errorf("result = %q (%s), want the entry refused", res.Result, res.Message)
	}
}

// The field is gone from under the title: the answer is refused, in
// both recorded styles.
func TestSignInRefusesWhenTheFieldIsGone(t *testing.T) {
	for _, c := range []struct {
		name, title, label string
		marked             bool
	}{
		{"opencode label box", "Connect an integration", "Code", false},
		{"claude marked box", "Paste code here if prompted", "Paste code here if prompted", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			box := signInBox(c.title, c.label, "", c.marked)
			gone := signInBoxNoField(c.title)
			r := newPinRig(t, "1.2.3", box, gone)
			res, typed, _ := takeSignIn(t, r, "neutral-entry 73")
			if len(typed) != 0 {
				t.Errorf("the wrong field took the entry: %d typed, want none", len(typed))
			}
			if res.Result == harness.ResultApplied {
				t.Errorf("result = %q (%s), want the entry refused", res.Result, res.Message)
			}
		})
	}
}

// Another menu says the same title and the field sits elsewhere in it:
// the answer is refused, in both recorded styles.
func TestSignInRefusesWhenAnotherMenuSaysTheSameTitle(t *testing.T) {
	for _, c := range []struct {
		name, title, label string
		marked             bool
	}{
		{"opencode label box", "Connect an integration", "Code", false},
		{"claude marked box", "Paste code here if prompted", "Paste code here if prompted", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			box := signInBox(c.title, c.label, "", c.marked)
			moved := signInBoxMoved(c.title, c.label, "", c.marked)
			r := newPinRig(t, "1.2.3", box, moved)
			res, typed, _ := takeSignIn(t, r, "neutral-entry 73")
			if len(typed) != 0 {
				t.Errorf("the wrong field took the entry: %d typed, want none", len(typed))
			}
			if res.Result == harness.ResultApplied {
				t.Errorf("result = %q (%s), want the entry refused", res.Result, res.Message)
			}
		})
	}
}

// The screen changed after the words were typed in: the pane must see
// no Enter at all.
func TestSignInPressesNoEnterWhenTheScreenChangedBeforeEnter(t *testing.T) {
	const title, label, entry = "Connect an integration", "Code", "neutral-entry 73"
	box := signInBox(title, label, "", false)
	takenBox := signInBox(title, label, entry, false)
	for _, c := range []struct {
		name  string
		after string
	}{
		{"the label changed", signInBox(title, "Name", entry, false)},
		{"the field moved", signInBoxMoved(title, label, entry, false)},
		{"another menu", signInBox("Sign in to your account", "Name", entry, false)},
		{"other text", signInBox(title, label, "typed at the desk", false)},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newPinRig(t, "1.2.3", box, box, takenBox, c.after)
			res, typed, keys := takeSignIn(t, r, entry)
			if len(typed) != 1 {
				t.Errorf("the entry was typed %d times, want once", len(typed))
			}
			for _, k := range keys {
				if k == "Enter" {
					t.Errorf("the pane saw Enter, want none: the screen changed before it")
				}
			}
			if res.Result == harness.ResultApplied {
				t.Errorf("result = applied, want no Enter")
			}
		})
	}
}

// A normal sign-in goes through end to end: the field takes the entry,
// Enter is pressed, and the screen after it is a menu.
func TestANormalSignInGoesThroughToEnd(t *testing.T) {
	const entry = "neutral-entry 73"
	list := "╭─ Choose ─────────╮\n│ ❯ one            │\n│   two            │\n│ ⏎ select  ⎋ back │\n╰──────────────────╯"
	for _, c := range []struct {
		name   string
		title  string
		label  string
		marked bool
		hidden bool
	}{
		{"a masked field", "Connect an integration", "Code", false, true},
		{"a visible field", "Paste code here if prompted", "Paste code here if prompted", true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			content := entry
			if c.hidden {
				content = strings.Repeat("•", len([]rune(entry)))
			}
			box := signInBox(c.title, c.label, "", c.marked)
			takenBox := signInBox(c.title, c.label, content, c.marked)
			r := newPinRig(t, "1.2.3", box, box, takenBox, takenBox, list, list, list)
			res, typed, keys := takeSignIn(t, r, entry)
			if len(typed) != 1 || typed[0] != entry {
				t.Errorf("typed = %q, want the entry once", typed)
			}
			entered := false
			for _, k := range keys {
				if k == "Enter" {
					entered = true
				}
			}
			if !entered {
				t.Errorf("the pane saw %d keys, none Enter", len(keys))
			}
			if res.Result != harness.ResultApplied {
				t.Errorf("result = %q (%s), want the sign-in taken up", res.Result, res.Message)
			}
		})
	}
}

// A refused answer is followed by the next field: the box says the
// entry did not take, and the field under the title is the next one,
// answered through the re-pin.
func TestARefusedAnswerIsFollowedByTheNextField(t *testing.T) {
	const entry, next = "neutral-entry 73", "second-entry 73"
	title := "Connect an integration"
	code := signInBox(title, "Code", "", false)
	name := signInBox(title, "Name", "", false)
	list := "╭─ Choose ─────────╮\n│ ❯ one            │\n│   two            │\n│ ⏎ select  ⎋ back │\n╰──────────────────╯"
	r := newPinRig(t, "1.2.3",
		code, code,
		signInBox(title, "Code", entry, false),
		signInBox(title, "Code", entry, false),
		name, name,
		signInBox(title, "Name", next, false),
		signInBox(title, "Name", next, false),
		list, list, list)
	res, _, _ := takeSignIn(t, r, entry)
	if res.Result != harness.ResultFailed || !strings.Contains(res.Message, "did not accept") {
		t.Fatalf("result = %q (%s), want the entry refused", res.Result, res.Message)
	}
	if strings.Contains(res.Message, entry) {
		t.Errorf("the refusal repeats the entry: %q", res.Message)
	}
	if items, _, _ := r.e.log.Since(r.id, 0, 100); len(items) > 0 {
		for _, it := range items {
			wire, _ := json.Marshal(it)
			if strings.Contains(string(wire), entry) || strings.Contains(string(wire), next) {
				t.Errorf("the log carries an entry: %s", wire)
			}
		}
	}
	// The next field is answered through the re-pin.
	v, _ := json.Marshal(next)
	tok, _ := json.Marshal(res.Screen.Interaction)
	res2, err := r.e.Act(context.Background(), harness.ActionRequest{
		Session: r.id, Action: "terminal.input", Target: promptField,
		Args: map[string]json.RawMessage{"value": v, "interaction": tok},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.pane.mu.Lock()
	typed2, keys := r.pane.typed, r.pane.keys
	r.pane.mu.Unlock()
	if len(typed2) != 2 || typed2[0] != entry || typed2[1] != next {
		t.Errorf("typed = %q, want both entries once", typed2)
	}
	entered := 0
	for _, k := range keys {
		if k == "Enter" {
			entered++
		}
	}
	if entered != 2 {
		t.Errorf("the pane saw %d Enters, want 2", entered)
	}
	if res2.Result != harness.ResultApplied {
		t.Errorf("result = %q (%s), want the sign-in taken up", res2.Result, res2.Message)
	}
}
