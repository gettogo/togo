package approval

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/gettogo/togo/helper/internal/tmux"
)

// askPane shows recorded screens of Claude Code 2.1.347's question
// dialog: after the free-text row's digit, open, or the screen of after.
type askPane struct {
	mu     sync.Mutex
	screen string
	open   string // what the digit 3 shows
	words  string // what the words show, when set
	sent   [][]string
}

func (p *askPane) ListSessions(context.Context) ([]tmux.SessionInfo, error) { return nil, nil }
func (p *askPane) PasteText(context.Context, string, string) error          { return nil }
func (p *askPane) CapturePane(context.Context, string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.screen, nil
}
func (p *askPane) SendKeys(_ context.Context, _ string, _ bool, keys ...string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = append(p.sent, keys)
	switch {
	case len(keys) == 1 && keys[0] == "3":
		p.screen = p.open
	case len(keys) == 1 && keys[0] == "Enter":
		p.screen = "$ "
	case p.words != "":
		p.screen = p.words
	}
	return nil
}

func askScreen(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "detect", "testdata", "claude", "ask", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The free-text row's digit went out and the screen shows something else
// than this question's row opened: the words are not typed.
func TestWordsGoOnlyIntoTheQuestionsOwnOpenedRow(t *testing.T) {
	fastAsk(t)
	b, err := os.ReadFile(filepath.Join("..", "detect", "testdata", "claude", "ask-single.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, screen := range []string{askScreen(t, "ask1"), string(b)} {
		pane := &askPane{screen: screen, open: "$ "}
		st := New(Config{Tmux: pane, Pub: &fakePub{}})
		err := st.AnswerAsk(context.Background(), sess, []AskAnswer{{Prompt: "Which color do you prefer?", Text: "teal please"}})
		if err == nil {
			t.Fatal("answered")
		}
		for _, k := range pane.sent {
			if len(k) == 1 && k[0] == "teal please" {
				t.Fatalf("words typed into another screen: %q", pane.sent)
			}
		}
	}
}

// Claude Code 2.1.347 as recorded: the digit opens the row, the words
// show in it, and only then Enter goes. An answer that stopped after a
// key is a doubt.
func TestWordsGoIntoTheRecordedOpenRow(t *testing.T) {
	fastAsk(t)
	pane := &askPane{screen: askScreen(t, "ask1"), open: askScreen(t, "ask1-3"), words: askScreen(t, "ask1-words")}
	st := New(Config{Tmux: pane, Pub: &fakePub{}})
	if err := st.AnswerAsk(context.Background(), sess, []AskAnswer{{Prompt: "Which color do you prefer?", Text: "teal please"}}); err != nil {
		t.Fatal(err)
	}
	if want := [][]string{{"3"}, {"teal please"}, {"Enter"}}; len(pane.sent) != 3 || pane.sent[1][0] != want[1][0] || pane.sent[2][0] != "Enter" {
		t.Fatalf("sent %q", pane.sent)
	}

	pane = &askPane{screen: askScreen(t, "ask1"), open: "$ "}
	st = New(Config{Tmux: pane, Pub: &fakePub{}})
	err := st.AnswerAsk(context.Background(), sess, []AskAnswer{{Prompt: "Which color do you prefer?", Text: "teal please"}})
	var de *DoubtError
	if !errors.As(err, &de) {
		t.Fatalf("err %v, want a doubt", err)
	}
}
