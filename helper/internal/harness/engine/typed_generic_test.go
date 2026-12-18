package engine

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/session"
)

// fakenoinput types commands like Pi, Copilot, Goose, Kimi, Droid,
// Auggie, Vibe and Aider: no input line pattern declared.
func init() {
	harness.RegisterAdapterFile("fakenoinput", []byte(`
adapter: fakenoinput
name: Fake TUI
revision: 1
match: { agents: [fakenoinput] }
capabilities: [chat, commands]
actions:
  login: { type: { text: '/login {{.id}}', submit: true }, stability: documented }
`))
}

func newGenericEngine(t *testing.T, id string, p *inputPane) *Engine {
	t.Helper()
	p.idle, p.holding, p.popup = screenFile(t, "omp-idle"), screenFile(t, "omp-leftover"), screenFile(t, "omp-popup")
	e := New(Config{
		Sessions: fakeSessions{id: session.Session{ID: id, Agent: "fakenoinput", Managed: true, Cwd: t.TempDir(), Command: []string{"fakenoinput"}}},
		Typist:   p, Marker: &fakeMarker{}, Screen: p.Screen, Home: t.TempDir(),
		LoginPath: func(context.Context) string { return "/bin:/usr/bin" },
		Log:       &Log{NewEpoch: func() string { return "e1" }},
		Scale:     0.05,
	})
	t.Cleanup(func() { e.Forget(id) })
	if _, err := e.Describe(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	return e
}

// With no input pattern, the row the typed command shows on is read back
// after Enter: still holding it means the TUI did not take the Enter.
func TestGenericTypedCommandNotTakenFails(t *testing.T) {
	t.Parallel()
	const id = "s_fakegen001"
	p := &inputPane{}
	e := newGenericEngine(t, id, p)
	res, err := login(e, id)
	if err != nil || res.Result != harness.ResultFailed || !strings.Contains(res.Message, "still") {
		t.Fatalf("login = %+v, %v; want a failure", res, err)
	}
	if p.enters != 2 {
		t.Fatalf("enters %d, want one retry", p.enters)
	}
}

// A completion list under a typed command, on an agent whose list was
// never recorded, cannot be told from another input line: no Enter at
// all, and the command is never called sent.
func TestGenericCompletionIsNotCalledSent(t *testing.T) {
	t.Parallel()
	const id = "s_fakegen002"
	p := &inputPane{popupOnType: true, enterSubmits: true, completion: "/login amazon-bedrock"}
	e := newGenericEngine(t, id, p)
	res, err := login(e, id)
	if err != nil || res.Result != harness.ResultFailed || !strings.Contains(res.Message, "not given Enter") {
		t.Fatalf("login = %+v, %v", res, err)
	}
	if p.enters != 0 || len(p.submitted) != 0 {
		t.Fatalf("enters %d, submitted %q", p.enters, p.submitted)
	}
}

// The second Enter rests on a read of its own. A read right after the
// first Enter that showed the command still held, followed by reads that
// fail, is no ground for it.
func TestGenericSecondEnterNeedsItsOwnRead(t *testing.T) {
	t.Parallel()
	const id = "s_fakegen004"
	p := &inputPane{blindAfterEnter: true, goodReads: 1}
	e := newGenericEngine(t, id, p)
	res, err := login(e, id)
	if err != nil || res.Result != harness.ResultFailed || !strings.Contains(res.Message, "could not be read after Enter") {
		t.Fatalf("login = %+v, %v; want a failure naming the unread screen", res, err)
	}
	if p.enters != 1 {
		t.Fatalf("enters %d, want no second Enter", p.enters)
	}
}

// stillPane is a TUI that draws the same screen whatever is typed: a
// dialog took the keys, or the typing went nowhere.
type stillPane struct {
	mu     sync.Mutex
	screen string
	typed  []string
	keys   []string
}

func (p *stillPane) Type(_ context.Context, _, text string, _, _ bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.typed = append(p.typed, text)
	return nil
}

func (p *stillPane) Keys(_ context.Context, _ string, keys ...string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.keys = append(p.keys, keys...)
	return nil
}

func (p *stillPane) Screen(context.Context, string) (string, error) { return p.screen, nil }

// A row that showed the command before it was typed is not the typed
// command: an earlier echo of the same command, or a list's row that ends
// with it, gets no Enter.
func TestGenericRowFromBeforeTypingGetsNoEnter(t *testing.T) {
	t.Parallel()
	for i, screen := range []string{
		"> /login anthropic\nLogged in.\n\nworking",
		"Commands\n  /logout\n* /login anthropic\n",
	} {
		id := "s_fakegen01" + string(rune('0'+i))
		p := &stillPane{screen: screen}
		e := New(Config{
			Sessions: fakeSessions{id: session.Session{ID: id, Agent: "fakenoinput", Managed: true, Cwd: t.TempDir(), Command: []string{"fakenoinput"}}},
			Typist:   p, Marker: &fakeMarker{}, Screen: p.Screen, Home: t.TempDir(),
			LoginPath: func(context.Context) string { return "/bin:/usr/bin" },
			Log:       &Log{NewEpoch: func() string { return "e1" }},
			Scale:     0.05,
		})
		t.Cleanup(func() { e.Forget(id) })
		if _, err := e.Describe(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		res, err := login(e, id)
		if slices.Contains(p.keys, "Enter") {
			t.Errorf("screen %q: Enter was pressed (%+v, %v)", screen, res, err)
		}
		if len(p.typed) == 1 && (err != nil || res.Result != harness.ResultFailed || !strings.Contains(res.Message, "was not given Enter")) {
			t.Errorf("screen %q: login = %+v, %v; want a failure saying Enter was withheld", screen, res, err)
		}
	}
}

// A command the TUI takes is sent once.
func TestGenericTypedCommandTaken(t *testing.T) {
	t.Parallel()
	const id = "s_fakegen003"
	p := &inputPane{enterSubmits: true}
	e := newGenericEngine(t, id, p)
	res, err := login(e, id)
	if err != nil || res.Result == harness.ResultFailed {
		t.Fatalf("login = %+v, %v", res, err)
	}
	if p.enters != 1 || len(p.submitted) != 1 || p.submitted[0] != "/login anthropic" {
		t.Fatalf("enters %d submitted %q", p.enters, p.submitted)
	}
}

// A footer's "/ commands" key hint is no command: Copilot CLI 1.0.107 drew
// "· / commands   Claude Haiku 5.5" under a /model it had taken, and the
// switch was reported as changed to another command.
func TestRowCommandSkipsKeyHints(t *testing.T) {
	t.Parallel()
	for row, want := range map[string]string{
		" ← open sidebar · Interactive · Manual Approval · / commands   Claude Haiku 5.5": "",
		"❯ /model claude-haiku-4.5": "/model claude-haiku-4.5",
		"│ /login amazon-bedrock │": "/login amazon-bedrock",
		"/":                         "",
	} {
		if got := rowCommand(row); got != want {
			t.Errorf("rowCommand(%q) = %q, want %q", row, got, want)
		}
	}
}

// Goose keeps a sent line on screen as "> /mode chat" and draws a fresh
// "> " input line under its reply: the command was taken, and no second
// Enter goes in. A line still at the bottom with nothing under it is not.
func TestNewPromptBelowTheEcho(t *testing.T) {
	t.Parallel()
	taken := []string{"> Reply with only the word ok.", "ok", "> /mode chat", "", "mode: Goose mode set to 'chat'",
		"  ━━━━╌╌╌╌ 21% 14k/66k", "> Enter to send · Ctrl+J newline"}
	if !newPromptBelow(taken, 2, "/mode chat") {
		t.Fatal("goose's fresh input line was not seen")
	}
	waiting := []string{"> Reply with only the word ok.", "ok", "> /mode chat", "  /mode   Set the goose mode"}
	if newPromptBelow(waiting, 2, "/mode chat") {
		t.Fatal("a popup row counted as a new input line")
	}
	if newPromptBelow([]string{"/mode chat", "/mode chat x"}, 0, "/mode chat") {
		t.Fatal("a row with no prompt mark")
	}
}
