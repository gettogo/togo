package dispatch

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// redraw is a recorded screen with another command, or folder, of its
// dialog: a row between edges keeps its width.
func redraw(t *testing.T, screen, from, to string) string {
	t.Helper()
	rows := strings.Split(screen, "\n")
	for i := len(rows) - 1; i >= 0; i-- {
		if !strings.Contains(rows[i], from) {
			continue
		}
		pad := max(0, len(to)-len(from))
		now := strings.Replace(rows[i], from+strings.Repeat(" ", pad), to+strings.Repeat(" ", max(0, len(from)-len(to))), 1)
		if now == rows[i] {
			now = strings.Replace(rows[i], from, to, 1)
		}
		rows[i] = now
		return strings.Join(rows, "\n")
	}
	t.Fatalf("%q is not on the screen", from)
	return ""
}

func (r *servedRig) showDialog(text string) {
	r.Term.Open(&enginetest.Dialog{Screen: enginetest.Screen{Rows: strings.Split(text, "\n")}})
	r.Look()
}

func (r *servedRig) recorded(agent, screen string) string {
	return strings.Join(r.Term.MustCapture("detect/testdata/"+agent+"/"+screen+".txt").Rows, "\n")
}

// Kimi records its approval as a request of its own, with the command. It
// is answered in the dialog the watcher read, and only while both name the
// same command in this folder.
func TestAKimiApprovalIsAnsweredFromItsRecord(t *testing.T) {
	for name, tc := range map[string]struct {
		drawn, folder string
		live          bool
	}{"the same": {"make", "", true}, "another command": {"make clean", "", false}, "another folder": {"make", "/elsewhere", false}} {
		t.Run(name, func(t *testing.T) {
			env := support.NewEnv(t, 10*time.Minute)
			t.Setenv("HOME", env.Home)
			l, err := sessiongen.Write(env.Home, &sessiongen.Kimi{}, sessiongen.Script{Seed: 41, Start: env.Start, Cwd: env.Cwd, Turns: []sessiongen.Turn{{Say: 20}}})
			if err != nil {
				t.Fatal(err)
			}
			r := newServedRig(t, env, "kimi")
			support.SettleUntil(r.Rig, 1)
			// As recorded from 2.5.3 (testdata/wire-prompts.jsonl).
			b, _ := json.Marshal(map[string]any{"type": "interaction.request", "agentId": "main", "id": "approval_1", "kind": "approval", "toolCallId": "call_1", "time": time.Now().UnixMilli(),
				"request": map[string]any{"id": "approval_1", "agentId": "main", "turnId": 2, "toolCallId": "call_1", "toolName": "Bash", "action": "Running: make",
					"display": map[string]any{"kind": "command", "command": "make", "cwd": env.Cwd, "language": "bash"}}})
			f, err := os.OpenFile(l.Main(), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.Write(append(b, '\n')); err != nil {
				t.Fatal(err)
			}
			f.Close()
			r.SettleUntil(support.Quick, func(st enginetest.State) bool {
				return len(support.Items(st, support.OfKind(harness.KindQuestion))) == 1
			})
			if tc.folder == "" {
				tc.folder = env.Cwd
			}
			r.showDialog(redraw(t, redraw(t, r.recorded("kimi", "real-run-command"), "$ make", "$ "+tc.drawn), "/tmp/w/proj", tc.folder))
			q := r.open(t, func(q *workspace.Request, offered bool) bool {
				return q.Action.SubjectKind == "command" && (q.ResponseMode == "live") == tc.live && offered == tc.live && len(q.Choices) == 3
			})
			got := r.submit(t, "k1", pick(q, "Reject"))
			if keys := r.Term.KeysSent(); tc.live && (got.State == "refused" || got.State == "withdrawn" || !slices.Equal(keys, []string{"3"})) || !tc.live && (got.State != "refused" || len(keys) != 0) {
				t.Fatalf("%+v, keys %q", got, keys)
			}
		})
	}
}
