package approval

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gettogo/togo/helper/internal/tmux"
)

// shown is a screen as a plain and a styled capture read it.
type shown struct{ plain, styled string }

// askPane shows recorded screens of Claude Code 2.1.347's question
// dialog, plain and styled: closed, then open after the row's digit, then
// with the words after they are typed, then gone after Enter.
type askPane struct {
	mu                 sync.Mutex
	now, open, typedIn shown
	sent               [][]string
}

func (p *askPane) ListSessions(context.Context) ([]tmux.SessionInfo, error) { return nil, nil }
func (p *askPane) PasteText(context.Context, string, string) error          { return nil }
func (p *askPane) CapturePane(context.Context, string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.now.plain, nil
}
func (p *askPane) CapturePaneStyled(context.Context, string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.now.styled, nil
}
func (p *askPane) SendKeys(_ context.Context, _ string, _ bool, keys ...string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = append(p.sent, keys)
	switch {
	case len(keys) == 1 && keys[0] == "3":
		p.now = p.open
	case len(keys) == 1 && keys[0] == "Enter":
		p.now = shown{"$ ", "$ "}
	default:
		p.now = p.typedIn
	}
	return nil
}

func askFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "detect", "testdata", "claude", "ask", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// askShown reads recorded screen name, its row's words replaced by words
// when given: the desk recording holds "Type something else" typed.
func askShown(t *testing.T, name, words string) shown {
	s := shown{askFile(t, name+".txt"), askFile(t, name+".ansi")}
	if words != "" {
		s.plain = strings.Replace(s.plain, "3. Type something else", "3. "+words, 1)
		s.styled = strings.Replace(s.styled, "Type something else", words, 1)
	}
	return s
}

func answerWords(t *testing.T, p *askPane, words string) error {
	fastAsk(t)
	st := New(Config{Tmux: p, Pub: &fakePub{}})
	return st.AnswerAsk(context.Background(), sess, []AskAnswer{{Prompt: "Which color do you prefer?", Text: words}})
}

// As recorded: the digit opens the row, the words show in it exactly, and
// only then Enter goes.
func TestWordsGoIntoTheRecordedOpenRow(t *testing.T) {
	p := &askPane{now: askShown(t, "ask2", ""), open: askShown(t, "ask2-3", ""), typedIn: askShown(t, "ask2-desk", "teal please")}
	if err := answerWords(t, p, "teal please"); err != nil {
		t.Fatal(err)
	}
	if len(p.sent) != 3 || p.sent[1][0] != "teal please" || p.sent[2][0] != "Enter" {
		t.Fatalf("sent %q", p.sent)
	}
}

// Anything but this question's own row, open and empty, after the digit,
// and the words are not typed; anything but the row holding exactly the
// words, on one row, and Enter does not go. Both stops are a doubt.
func TestWordsGoOnlyIntoTheQuestionsOwnOpenedRow(t *testing.T) {
	open, holding := askShown(t, "ask2-3", ""), askShown(t, "ask2-desk", "teal please")
	for name, c := range map[string]struct {
		open, typedIn shown
		keys          int
	}{
		"another screen":                 {shown{"$ ", "$ "}, holding, 1},
		"the desk's words, not dim":      {askShown(t, "ask2-desk", ""), holding, 1},
		"words that only begin the same": {askShown(t, "ask2-desk", "Type something else entirely"), holding, 1},
		"two spaces":                     {open, askShown(t, "ask2-desk", "teal  please"), 2},
		"a row under them":               {open, shown{holding.plain + "\n       more", holding.styled + "\n       more"}, 2},
		"another screen after":           {open, shown{"$ teal please", "$ teal please"}, 2},
	} {
		p := &askPane{now: askShown(t, "ask2", ""), open: c.open, typedIn: c.typedIn}
		err := answerWords(t, p, "teal please")
		var de *DoubtError
		if !errors.As(err, &de) || len(p.sent) != c.keys {
			t.Fatalf("%s: err %v, sent %q", name, err, p.sent)
		}
	}
}

// A dialog whose row was not recorded open, as Claude Code 2.1.319's,
// gets no key at all.
func TestWordsGoIntoNoUnrecordedRow(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "detect", "testdata", "claude", "ask-single.txt"))
	if err != nil {
		t.Fatal(err)
	}
	p := &askPane{now: shown{string(b), string(b)}, open: askShown(t, "ask2-3", "")}
	if err := answerWords(t, p, "teal please"); err == nil || len(p.sent) != 0 {
		t.Fatalf("err %v, sent %q", err, p.sent)
	}
}
