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
	id = ownSession(id)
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
	t.Parallel()
	for _, rec := range signInRecordings {
		t.Run(rec.agent, func(t *testing.T) {
			t.Parallel()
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
			r.e.openPrompt(withMenuConv(ctx, s), s, p.Title, p, nil)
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

// inputAct sends an entry the way the app does: to the prompt's field,
// with the screen's interaction and, where given, the entry's request id.
func inputAct(t *testing.T, r *fieldRig, token, value, request string) harness.ActionResult {
	t.Helper()
	v, _ := json.Marshal(value)
	tok, _ := json.Marshal(token)
	args := map[string]json.RawMessage{"value": v, "interaction": tok}
	if request != "" {
		args["requestId"], _ = json.Marshal(request)
	}
	res, err := r.e.Act(context.Background(), harness.ActionRequest{
		Session: r.id, Action: "terminal.input", Target: promptField, Args: args})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (r *fieldRig) counts() (typed, enters int) {
	r.pane.mu.Lock()
	defer r.pane.mu.Unlock()
	for _, k := range r.pane.keys {
		if k == "Enter" {
			enters++
		}
	}
	return len(r.pane.typed), enters
}

func (r *fieldRig) attach(t *testing.T) *harness.Screen {
	t.Helper()
	res, err := r.e.Act(context.Background(), harness.ActionRequest{Session: r.id, Action: "terminal.attach"})
	if err != nil || res.Screen == nil || res.Screen.Interaction == "" {
		t.Fatalf("attach: %v", err)
	}
	return res.Screen
}

// The sign-in's next field takes the place of the one answered, under
// the same title: the entry was taken, and the next field comes with a
// token of its own. The request for the field before, sent again, is
// refused before anything is typed.
func TestTheNextFieldHasATokenOfItsOwn(t *testing.T) {
	t.Parallel()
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
	first := r.attach(t)
	res := inputAct(t, r, first.Interaction, entry, "")
	if res.Result != harness.ResultApplied || res.Screen == nil || res.Screen.Interaction == first.Interaction {
		t.Fatalf("result %q, want the entry taken and the next field with a new token", res.Result)
	}
	if label := res.Screen.Settings.Sections[0].Fields[0].Label; label != "Name" {
		t.Errorf("next field label %q, want Name", label)
	}
	if again := inputAct(t, r, first.Interaction, entry, ""); again.Result == harness.ResultApplied {
		t.Errorf("the request for the field before was taken by the next one")
	}
	if typed, enters := r.counts(); typed != 1 || enters != 1 {
		t.Fatalf("typed %d, Enter %d after the old request again; want 1 and 1", typed, enters)
	}
	if done := inputAct(t, r, res.Screen.Interaction, next, ""); done.Result != harness.ResultApplied {
		t.Errorf("result %q (%s), want the next field taken", done.Result, done.Message)
	}
	if typed, enters := r.counts(); typed != 2 || enters != 2 {
		t.Errorf("typed %d, Enter %d; want 2 and 2", typed, enters)
	}
}

// The same field shown empty again: the entry was refused. The field can
// be answered again through the same prompt, which the app keeps open
// only under the same token, but the same request sent again is not
// typed a second time. Nothing of the entry is in the refusal or the log.
func TestARefusedEntryCanBeEnteredAgainButNotReplayed(t *testing.T) {
	t.Parallel()
	const entry, retry = "neutral-entry 73", "second-entry 73"
	b := loadFieldBox(t, "omp-move-prompt.ansi")
	r := newFieldRig(t, func(typed, enters int) []string {
		switch {
		case enters == 2:
			return []string{afterList}
		case typed > enters:
			return []string{b.draw([]string{entry, retry}[typed-1])}
		}
		return []string{b.draw("")}
	})
	first := r.attach(t)
	res := inputAct(t, r, first.Interaction, entry, "req-1")
	if res.Result != harness.ResultFailed || !strings.Contains(res.Message, "did not accept") ||
		res.Screen == nil || res.Screen.Interaction != first.Interaction {
		t.Fatalf("result %q (%s), want the entry refused under the same token", res.Result, res.Message)
	}
	if strings.Contains(res.Message, entry) {
		t.Errorf("the refusal repeats the entry")
	}
	if items, _, _ := r.e.log.Since(r.id, 0, 100); len(items) > 0 {
		wire, _ := json.Marshal(items)
		if strings.Contains(string(wire), entry) {
			t.Errorf("the log carries the entry")
		}
	}
	if again := inputAct(t, r, first.Interaction, entry, "req-1"); again.Result == harness.ResultApplied {
		t.Errorf("the same request was taken twice")
	}
	if typed, _ := r.counts(); typed != 1 {
		t.Fatalf("typed %d after the same request again, want 1", typed)
	}
	if done := inputAct(t, r, first.Interaction, retry, "req-2"); done.Result != harness.ResultApplied {
		t.Errorf("result %q (%s), want the new entry taken", done.Result, done.Message)
	}
	if typed, enters := r.counts(); typed != 2 || enters != 2 {
		t.Errorf("typed %d, Enter %d; want 2 and 2", typed, enters)
	}
}
