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
		"cut in the middle": strings.Replace(recorded, `"arguments": {`, `"arguments": `, 1),
		"rows disagree":     strings.Replace(recorded, "    command: make\n", "    command: make test\n", 1),
		"another shell":     strings.Replace(recorded, `"tool_name": "shell"`, `"tool_name": "developer__shell"`, 1),
		"tool cut":          strings.Replace(strings.Replace(recorded, `"tool_name": "shell"`, `"tool_name": "deploy"`, 1), "      }\n    }\n", "      }\n", 1),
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

// A tool that runs no command has none to miss: its dialog, with the whole
// call on screen, is allowed, and only while it shows that call.
func TestAGooseToolIsAllowedByItsDialog(t *testing.T) {
	recorded := recordedScreen(t, "goose/real-permission")
	tool := strings.NewReplacer("▸ shell", "▸ write", "command: make", "path: a.go", `"tool_name": "shell"`, `"tool_name": "write"`, `"command": "make"`, `"path": "a.go"`).Replace(recorded)
	wrapped := strings.Replace(tool, `"path": "a.go"`, "\"path\": \"a long\nname.go\"", 1)
	for name, screen := range map[string]string{"whole": tool, "a wrapped line": wrapped} {
		for _, raw := range []string{"approve", "option:2", "deny"} {
			tm := &gooseTmux{fakeTmux{screen: screen}}
			st := New(Config{Tmux: tm, Pub: &fakePub{}})
			a := seen(t, st, screen)
			if a.Inspection == nil || a.Inspection.Source != wire.SourceScreen || a.Inspection.OmittedBytes != 0 {
				t.Fatalf("%s: %+v", name, a.Inspection)
			}
			if err := answerAs(st, a.RequestID, raw, true); reason(err) != "" || sentKeys(&tm.fakeTmux) == 0 {
				t.Errorf("%s, %s: %v", name, raw, err)
			}
		}
	}
	tm := &gooseTmux{fakeTmux{screen: tool}}
	st := New(Config{Tmux: tm, Pub: &fakePub{}})
	a := seen(t, st, tool)
	tm.screen = strings.Replace(tool, `"path": "a.go"`, `"path": "b.go"`, 1)
	if err := answerAs(st, a.RequestID, "approve", true); err == nil || sentKeys(&tm.fakeTmux) != 0 {
		t.Errorf("another file's dialog took the answer: %v", err)
	}
}
