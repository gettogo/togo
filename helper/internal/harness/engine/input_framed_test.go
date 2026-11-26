package engine

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/session"
)

// The input block of the real omp adapter, with composer.shape: claude
// (omp 19.2.1) drawing the input between two rules.
func ompAdapter(t *testing.T) *adapter {
	t.Helper()
	b, err := os.ReadFile("../adapters/omp/omp.yaml")
	if err != nil {
		t.Fatal(err)
	}
	a, err := compileAdapter(b, "test")
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestOmpReadsTheFramedInput(t *testing.T) {
	t.Parallel()
	a := ompAdapter(t)
	rule := strings.Repeat("─", 80)
	for name, want := range map[string]string{
		"omp-claude-idle":      "",
		"omp-claude-typed":     "probe: reply with pong",
		"omp-claude-two-lines": "first line\nsecond line",
		"omp-claude-menu":      "/mo", // not the menu's selected row
		"omp-idle":             "",    // the default shape reads as before
		"omp-leftover":         "/login anthropic",
	} {
		got, ok := a.readInput(screenFile(t, name))
		if !ok || got != want {
			t.Errorf("%s: input = %q, %v; want %q", name, got, ok, want)
		}
	}
	// A menu that ends in its own rule, with the status line below it:
	// its selected row is framed too, and the input above stays the input.
	menu := "chat\n" + rule + "\n❯ /mo\n" + rule + "\n❯ model  Model: x\n  move   Move it\n" + rule + "\n π · status\n"
	if got, ok := a.readInput(menu); !ok || got != "/mo" {
		t.Errorf("menu with a closing rule: input = %q, %v; want /mo", got, ok)
	}
	// An old block in chat with a dialog below it is not the input; with the
	// editor at the bottom, the editor is.
	stale := rule + "\n❯ old msg\n" + rule + "\nworking...\nAllow? (y/n)\n"
	if got, ok := a.readInput(stale); ok {
		t.Errorf("stale block above a dialog: read %q as the input", got)
	}
	if got, ok := a.readInput(stale + rule + "\n❯ new\n" + rule + "\n π · status\n"); !ok || got != "new" {
		t.Errorf("stale block above the editor: input = %q, %v; want new", got, ok)
	}
	// A draft that opens a menu may have rows below it.
	files := "chat\n" + rule + "\n❯ look at @src\n" + rule + "\n  src/a.go\n  src/b.go\n π · status\n"
	if got, ok := a.readInput(files); !ok || got != "look at @src" {
		t.Errorf("file menu: input = %q, %v", got, ok)
	}
	// omp's own picker is a box, not a frame.
	if got, ok := a.readInput(screenFile(t, "omp-claude-picker")); ok {
		t.Errorf("picker: read %q as the input", got)
	}
	// Chat text and other agents' prompts are not the input.
	for name, screen := range map[string]string{
		"chat":       "❯ run the build\n  then the tests\nnext line\n",
		"no rule":    "text\n❯ hello\n" + rule + "\n",
		"not closed": rule + "\n❯ hello\nnot indented\n" + rule + "\n",
		"open":       rule + "\n❯ hello\n  still going\n",
	} {
		if got, ok := a.readInput(screen); ok {
			t.Errorf("%s: read %q as the input", name, got)
		}
	}
}

// framedPane plays omp 19.2.1 with composer.shape: claude.
type framedPane struct {
	mu        sync.Mutex
	text      string
	mangle    string // shown in place of the typed text, when set
	submitted []string
	keys      []string
}

func (p *framedPane) Type(_ context.Context, _, text string, submit, _ bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.text += text
	if submit {
		p.enter()
	}
	return nil
}

func (p *framedPane) enter() {
	if p.text != "" {
		p.submitted = append(p.submitted, p.text)
		p.text = ""
	}
}

func (p *framedPane) Keys(_ context.Context, _ string, keys ...string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, k := range keys {
		p.keys = append(p.keys, k)
		switch k {
		case "Enter":
			p.enter()
		case "C-u":
			p.text = ""
		}
	}
	return nil
}

func (p *framedPane) Screen(context.Context, string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	rule := strings.Repeat("─", 80)
	in := "❯                                                   ⇧⇥ to change thinking effort"
	if p.text != "" {
		shown := p.text
		if p.mangle != "" {
			shown = p.mangle
		}
		in = "❯ " + shown
	}
	return "\n done\n\n" + rule + "\n" + in + "\n" + rule + "\n π · ◒ Model · ⑂ main\n", nil
}

func newFramedEngine(t *testing.T, id string, p *framedPane) *Engine {
	t.Helper()
	e := New(Config{
		Sessions: fakeSessions{id: session.Session{ID: id, Agent: "fakeframed", Managed: true, Cwd: t.TempDir(), Command: []string{"fakeframed"}}},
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

func init() {
	harness.RegisterAdapterFile("fakeframed", []byte(`
adapter: fakeframed
name: Fake framed
revision: 1
match: { agents: [fakeframed] }
capabilities: [chat]
input:
  line: '^╰─(?: (.*?))?(?:\s{2,}⇧⇥ to change thinking effort)?\s*$'
  framed:
    rule: '^─{20,}$'
    line: '^❯(?: (.*?))?(?:\s{2,}⇧⇥ to change thinking effort)?\s*$'
    more: '^(?:  (.*))?$'
  clear: [End, C-u]
  dismiss: [Escape]
  suggestion: true
`))
}

// Seen live on omp 19.2.1 with composer.shape: claude: the prompt was typed,
// the input line was not found, and the send was refused.
func TestSendReadsTheFramedInput(t *testing.T) {
	t.Parallel()
	const id = "s_fakeframed1"
	p := &framedPane{}
	e := newFramedEngine(t, id, p)
	if err := say(e, id, "probe: reply with pong"); err != nil {
		t.Fatal(err)
	}
	if len(p.submitted) != 1 || p.submitted[0] != "probe: reply with pong" {
		t.Fatalf("submitted %q", p.submitted)
	}
}

// A send refused after the text was typed takes the text back out.
func TestRefusedSendClearsTheFramedInput(t *testing.T) {
	t.Parallel()
	const id = "s_fakeframed2"
	p := &framedPane{mangle: "something else"}
	e := newFramedEngine(t, id, p)
	if err := say(e, id, "probe: reply with pong"); err == nil {
		t.Fatal("send was not refused")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.text != "" || len(p.submitted) != 0 {
		t.Fatalf("input %q, submitted %q; want the typed text taken back and nothing sent", p.text, p.submitted)
	}
}
