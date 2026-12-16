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

// A refused answer is followed by the next field: the box shows its
// field empty again under the same title, with another label, and the
// next entry is answered through the re-pin.
func TestARefusedAnswerIsFollowedByTheNextField(t *testing.T) {
	const entry, next = "neutral-entry 73", "second-entry 73"
	b := loadFieldBox(t, "omp-move-prompt.ansi")
	r := newFieldRig(t, func(typed, enters int) []string {
		switch {
		case enters == 2:
			return []string{afterList}
		case typed == 2:
			return []string{b.swapped(next)}
		case enters == 1:
			return []string{b.swapped("")}
		case typed == 1:
			return []string{b.draw(entry)}
		}
		return []string{b.draw("")}
	})
	res, _, _ := r.answer(t, entry)
	if res.Result != harness.ResultFailed || !strings.Contains(res.Message, "did not accept") {
		t.Fatalf("result = %q (%s), want the entry refused", res.Result, res.Message)
	}
	if strings.Contains(res.Message, entry) {
		t.Errorf("the refusal repeats the entry")
	}
	if items, _, _ := r.e.log.Since(r.id, 0, 100); len(items) > 0 {
		for _, it := range items {
			wire, _ := json.Marshal(it)
			if strings.Contains(string(wire), entry) || strings.Contains(string(wire), next) {
				t.Errorf("the log carries an entry")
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
	typed, keys := r.pane.typed, r.pane.keys
	r.pane.mu.Unlock()
	if len(typed) != 2 || typed[0] != entry || typed[1] != next {
		t.Errorf("typed %d entries, want both once and in order", len(typed))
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
		t.Errorf("result = %q (%s), want the next field taken", res2.Result, res2.Message)
	}
}
