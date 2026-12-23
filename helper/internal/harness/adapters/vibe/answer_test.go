package vibe

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/tmux"
)

// permissionPane shows one recorded permission until a digit picks a row.
type permissionPane struct {
	mu     sync.Mutex
	screen string
	sent   []string
}

func (p *permissionPane) ListSessions(context.Context) ([]tmux.SessionInfo, error) { return nil, nil }
func (p *permissionPane) PasteText(context.Context, string, string) error          { return nil }

func (p *permissionPane) CapturePane(context.Context, string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.sent) > 0 {
		return "⏵ Ran 1 command\n\n>\n", nil
	}
	return p.screen, nil
}

func (p *permissionPane) SendKeys(_ context.Context, _ string, _ bool, keys ...string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = append(p.sent, keys...)
	return nil
}

type noEvents struct{}

func (noEvents) Publish(string, *string, any) {}

// answerPermission answers the recorded approval on screen with label.
func answerPermission(prompt, screen, label string) ([]string, error) {
	pane := &permissionPane{screen: screen}
	st := approval.New(approval.Config{Tmux: pane, Pub: noEvents{}})
	err := st.AnswerChoice(context.Background(), "s_aaaaaaaaaa", []approval.AskAnswer{{Prompt: prompt, Labels: []string{label}}})
	return pane.sent, err
}

// recordedPermission is the prompt the journal's approval is asked under.
func recordedPermission(t *testing.T) string {
	t.Helper()
	_, order := replay(t, newTestSession(t, t.TempDir()), "journal-approval.jsonl")
	for _, x := range order {
		if x.Kind == harness.KindQuestion && x.Question.Approve != "" {
			return x.Question.Questions[0].Prompt
		}
	}
	t.Fatal("the journal holds no approval")
	return ""
}

func permissionScreen(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/screens/" + name + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The journal's approval and the dialog on screen are the same prompt, so
// the chat's card is answered with its row's digit, at both widths.
func TestARecordedPermissionIsAnsweredOnItsScreen(t *testing.T) {
	prompt := recordedPermission(t)
	for _, name := range []string{"real-permission-80", "real-permission-47"} {
		for label, key := range map[string]string{"Allow once": "1", "Deny": "4"} {
			sent, err := answerPermission(prompt, permissionScreen(t, name), label)
			if err != nil || !slices.Equal(sent, []string{key}) {
				t.Errorf("%s, %s: keys %q, %v", name, label, sent, err)
			}
		}
	}
}

// No key goes to a dialog that draws another command, more of one, or a
// part of the one recorded.
func TestAPermissionThatDrawsAnotherCommandGetsNoKey(t *testing.T) {
	prompt, screen := recordedPermission(t), permissionScreen(t, "real-permission-47")
	const row = "│ touch x.txt                                 │\n"
	if !strings.Contains(screen, row) {
		t.Fatal("the recording lost its command")
	}
	for name, drawn := range map[string]string{
		"another":    "│ touch y.txt                                 │\n",
		"second row": row + "│ rm -rf build                                │\n",
		"dashes":     row + "│ ---                                         │\n",
		"part":       "│ touch x.t…                                  │\n",
		"none":       "",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if sent, err := answerPermission(prompt, strings.Replace(screen, row, drawn, 1), "Allow once"); err == nil || len(sent) != 0 {
				t.Errorf("keys %q, %v", sent, err)
			}
		})
	}
}

// A capital, or a space inside quotes, makes another command: the dialog of
// one takes no answer for the other.
func TestAPermissionIsComparedLetterForLetter(t *testing.T) {
	prompt, screen := recordedPermission(t), permissionScreen(t, "real-permission-47")
	const command, row = "touch x.txt", "│ touch x.txt                                 │\n"
	if !strings.Contains(prompt, command) || !strings.Contains(screen, row) {
		t.Fatal("the recording lost its command")
	}
	for _, tc := range []struct {
		record, drawn string
		same          bool
	}{
		{"touch x.txt", "touch X.txt", false},
		{"touch X.txt", "touch x.txt", false},
		{`echo "a  b"`, `echo "a b"`, false},
		{`echo "a b"`, `echo "a  b"`, false},
		{`echo "a  b"`, `echo "a  b"`, true},
	} {
		drawn := strings.Replace(screen, row, "│ "+tc.drawn+strings.Repeat(" ", 44-len(tc.drawn))+"│\n", 1)
		sent, err := answerPermission(strings.Replace(prompt, command, tc.record, 1), drawn, "Allow once")
		if (err == nil) != tc.same || (len(sent) == 1) != tc.same {
			t.Errorf("%s on %s: keys %q, %v", tc.record, tc.drawn, sent, err)
		}
	}
}

// At Vibe's height limit the six lines of this command could be the
// first six of eight (real-long-lines-8-80x24). Only Deny is safe, even
// when the journal matches every visible line.
func TestAFullPermissionBoxOnlyTakesDeny(t *testing.T) {
	read := func(ext string) string {
		t.Helper()
		b, err := os.ReadFile("../../../detect/testdata/vibe/real-long-lines-6-80x24." + ext)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	screen := read("txt")
	prompt := "Permission for the file_system.bash tool (printf *)\n" + read("cmd")
	for _, l := range approvalLabels {
		t.Run(l.label, func(t *testing.T) {
			t.Parallel()
			keys, err := answerPermission(prompt, screen, l.label)
			if l.choice == "deny" {
				if err != nil || !slices.Equal(keys, []string{"4"}) {
					t.Errorf("Deny: keys %q, %v", keys, err)
				}
			} else if err == nil || len(keys) != 0 || !strings.Contains(err.Error(), "part of the request") {
				t.Errorf("keys %q, %v", keys, err)
			}
		})
	}
	keys, err := answerPermission(prompt, "\n"+screen, "Allow once")
	if err != nil || !slices.Equal(keys, []string{"1"}) {
		t.Errorf("taller pane: keys %q, %v", keys, err)
	}
}
