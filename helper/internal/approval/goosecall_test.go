package approval

import (
	"context"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/tmux"
	"github.com/gettogo/togo/helper/internal/wire"
)

// gooseTmux is a pane that Goose runs in.
type gooseTmux struct{ fakeTmux }

func (*gooseTmux) ListSessions(context.Context) ([]tmux.SessionInfo, error) {
	return []tmux.SessionInfo{{Name: sess, Agent: "goose"}}, nil
}

func seen(t *testing.T, st *Store, screen string) wire.Approval {
	t.Helper()
	p, ok := detect.Detect(screen)
	if !ok {
		t.Fatal("no prompt")
	}
	st.PromptSeen(context.Background(), sess, p)
	open := st.Pending(sess)
	if len(open) != 1 {
		t.Fatalf("open: %+v", open)
	}
	return open[0]
}

// Goose asks the same words about every call. An answer for one command
// must not reach the next, whether the new dialog was already read or not.
func TestAGooseAnswerStaysWithItsCommand(t *testing.T) {
	first := recordedScreen(t, "goose/real-permission")
	next := strings.NewReplacer("    command: make\n", "    command: make clean\n", `"command": "make"`, `"command": "make clean"`).Replace(first)
	if strings.Count(next, "make clean") != 2 {
		t.Fatal("not the recorded dialog")
	}
	for _, read := range []bool{true, false} {
		for _, raw := range []string{"approve", "option:1", "option:2", "deny"} {
			tm := &gooseTmux{fakeTmux{screen: first}}
			st := New(Config{Tmux: tm, Pub: &fakePub{}})
			a := seen(t, st, first)
			if again := seen(t, st, first); again.RequestID != a.RequestID || a.Inspection.Text != "make" {
				t.Fatalf("read again: %+v, then %+v", a, again)
			}
			tm.screen = next
			if read {
				if b := seen(t, st, next); b.RequestID == a.RequestID || b.Inspection.Text != "make clean" {
					t.Fatalf("the next command: %+v", b)
				}
			}
			if err := answerAs(st, a.RequestID, raw, true); err == nil || sentKeys(&tm.fakeTmux) != 0 {
				t.Errorf("read %v, %s: %v, %d keys", read, raw, err, sentKeys(&tm.fakeTmux))
			}
		}
	}
}

// A call that cannot be read whole is not named by the question, so it is
// only denied.
func TestAGooseCallNotReadIsOnlyDenied(t *testing.T) {
	recorded := recordedScreen(t, "goose/real-permission")
	_, scrolled, _ := strings.Cut(recorded, "  Tool approval request\n")
	for name, screen := range map[string]string{
		"rows disagree":     strings.Replace(recorded, "    command: make\n", "    command: make test\n", 1),
		"another tool":      strings.Replace(recorded, `"tool_name": "shell"`, `"tool_name": "deploy"`, 1),
		"top not on screen": scrolled,
	} {
		tm := &gooseTmux{fakeTmux{screen: screen}}
		st := New(Config{Tmux: tm, Pub: &fakePub{}})
		a := seen(t, st, screen)
		for _, raw := range []string{"approve", "option:1", "option:2"} {
			if err := answerAs(st, a.RequestID, raw, true); reason(err) != inspection.NotWhole || sentKeys(&tm.fakeTmux) != 0 {
				t.Errorf("%s, %s: %v", name, raw, err)
			}
		}
		if err := answerAs(st, a.RequestID, "deny", true); reason(err) != "" || sentKeys(&tm.fakeTmux) == 0 {
			t.Errorf("%s: not denied: %v", name, err)
		}
	}
}
