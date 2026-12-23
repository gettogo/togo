package approval

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// spaceCases are a command a request was opened with and another the
// screen shows at the answer, alike but for spaces: the fingerprint
// cannot tell them apart.
var spaceCases = [][2]string{{"rm -rf /foo", "rm -rf / foo"}, {"echo  a   b", "echo a b"}}

func ompScreen(t *testing.T, command string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "detect", "testdata", "omp", "v19", "o1.txt"))
	if err != nil {
		t.Fatal(err)
	}
	line := "│ Command: touch a.txt" + strings.Repeat(" ", 56) + " │"
	want := "│ Command: " + command + strings.Repeat(" ", 67-len(command)) + " │"
	s := strings.Replace(string(b), line, want, 1)
	if s == string(b) {
		t.Fatal("the recorded screen changed")
	}
	return s
}

func claudeScreen(t *testing.T, command string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "detect", "testdata", "claude", "real-bash-wrapped-path.txt"))
	if err != nil {
		t.Fatal(err)
	}
	s := strings.ReplaceAll(string(b), "touch a.txt", command)
	return s
}

// A version 1 answer types nothing when the screen shows a command that
// differs from the one its request opened with only in spaces, for
// Claude Code and OMP, and the person is shown the new command as a new
// request.
func TestAVersionOneAnswerNeedsTheCommandWithItsSpaces(t *testing.T) {
	for _, agent := range []string{"claude", "omp"} {
		for _, c := range spaceCases {
			screen := claudeScreen
			if agent == "omp" {
				screen = ompScreen
			}
			first, second := screen(t, c[0]), screen(t, c[1])
			p, ok := detect.Detect(first)
			q, _ := detect.Detect(second)
			if !ok || p.Fingerprint != q.Fingerprint {
				t.Fatalf("%s %q: the fingerprints differ already", agent, c)
			}
			tm := &typedTmux{screen: first}
			st := New(Config{Tmux: tm, Pub: &fakePub{}})
			st.PromptSeen(context.Background(), typedSession, p)
			a := st.Pending(typedSession)[0]
			tm.show(second)
			err := st.Answer(context.Background(), a.RequestID, "approve", wire.ByPhone)
			wantKeys(t, tm.keys())
			wantConflict(t, err, wire.ConflictPromptGone, "")

			// The watcher reads the other command: a new request shows it.
			tm = &typedTmux{screen: first}
			st = New(Config{Tmux: tm, Pub: &fakePub{}})
			st.PromptSeen(context.Background(), typedSession, p)
			old := st.Pending(typedSession)[0]
			st.PromptSeen(context.Background(), typedSession, q)
			now := st.Pending(typedSession)
			if len(now) != 1 || now[0].RequestID == old.RequestID {
				t.Fatalf("%s %q: still the old request %+v", agent, c, now)
			}
			if e, ok := st.Ended(old.RequestID); !ok || e.Resolution != wire.ResolutionGone {
				t.Fatalf("%s %q: the old request ended %+v", agent, c, e)
			}
		}
	}
}

// A pane resized between the request and the answer still gets the
// answer: the same prompt recorded at two widths, for every agent with
// such a pair whose drawing stays the same.
func TestAResizedPromptIsStillAnswered(t *testing.T) {
	for _, pair := range [][2]string{
		{"amp/real-approval-80", "amp/real-approval-47"},
		{"omp/real-allow-tool-80x24", "omp/real-allow-tool-47col"},
		{"cline/real-permission-command", "cline/real-permission-command-47col"},
		{"droid/real-permission-command-80x24", "droid/real-permission-command-47"},
		{"aider/real-model-warning-url", "aider/real-model-warning-url-47col"},
		{"auggie/real-perm-80", "auggie/real-perm-47"},
		{"droid/real-permission-create-80x24", "droid/real-permission-create-47"},
		{"copilot/real-run-command-repo-80x24", "copilot/real-run-command-repo-47col"},
		{"cursor/real-plan-ready", "cursor/real-plan-ready-47"},
		{"crush/real-init-question", "crush/real-init-question-47col"},
	} {
		for _, order := range [][2]string{pair, {pair[1], pair[0]}} {
			read := func(name string) string {
				b, err := os.ReadFile(filepath.Join("..", "detect", "testdata", name+".txt"))
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			first, second := read(order[0]), read(order[1])
			p, _ := detect.Detect(first)
			if detect.Drawn(p.Snippet, p) == "" {
				t.Fatalf("%s names nothing to compare", order[0])
			}
			tm := &typedTmux{screen: first}
			st := New(Config{Tmux: tm, Pub: &fakePub{}})
			st.PromptSeen(context.Background(), typedSession, p)
			a := st.Pending(typedSession)[0]
			tm.show(second)
			// The first key is the evidence: a moved cursor the fake pane
			// does not draw may stop the rest.
			answer := "option:1"
			if a.Withheld() {
				answer = wire.DecisionDeny
			}
			_ = st.Answer(context.Background(), a.RequestID, answer, wire.ByPhone)
			if len(tm.keys()) == 0 {
				t.Fatalf("%s then %s: nothing typed", order[0], order[1])
			}
		}
	}
}

// A request kept over a restart keeps its drawing and is answered; one
// kept by a helper from before, without it, gets no key and closes as
// gone, and the prompt opens again as a new request.
func TestADrawingIsKeptOverARestart(t *testing.T) {
	for _, before := range []bool{false, true} {
		path := keptPath(t)
		screen := claudeScreen(t, "rm -rf /foo")
		tm := &typedTmux{screen: screen}
		st := kept(t, Config{Tmux: tm, Pub: &fakePub{}, Path: path})
		p, _ := detect.Detect(screen)
		st.PromptSeen(context.Background(), typedSession, p)
		old := st.Pending(typedSession)[0]
		st.Flush()
		if before {
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			cut := regexpDrawn.ReplaceAll(b, nil)
			if string(cut) == string(b) {
				t.Fatal("no drawing in the file")
			}
			if err := os.WriteFile(path, cut, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		pub := &fakePub{}
		st = kept(t, Config{Tmux: tm, Pub: pub, Path: path})
		if !before {
			if err := st.Answer(context.Background(), old.RequestID, "approve", wire.ByPhone); err != nil {
				t.Fatal(err)
			}
			wantKeys(t, tm.keys(), []string{"1"})
			continue
		}
		eventually(t, "the kept request to close", func() bool { return len(st.Pending(typedSession)) == 0 })
		if got := pub.closed(); len(got) != 1 || got[0] != wire.ResolutionGone {
			t.Fatalf("closed %v", got)
		}
		wantConflict(t, st.Answer(context.Background(), old.RequestID, "approve", wire.ByPhone), wire.ConflictPromptGone, "")
		st.PromptSeen(context.Background(), typedSession, p)
		if err := st.Answer(context.Background(), st.Pending(typedSession)[0].RequestID, "approve", wire.ByPhone); err != nil {
			t.Fatal(err)
		}
		wantKeys(t, tm.keys(), []string{"1"})
	}
}

var regexpDrawn = regexp.MustCompile(`,"drawn":"[^"]*"`)
