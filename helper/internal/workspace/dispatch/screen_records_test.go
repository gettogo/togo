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

// runningCommand waits for the command an agent's record holds as asked and
// not finished.
func (r *servedRig) runningCommand(t *testing.T) string {
	t.Helper()
	command := ""
	r.SettleUntil(support.Quick, func(st enginetest.State) bool {
		for _, it := range support.Items(st, support.OfKind(harness.KindTool)) {
			if it.Tool.Subject != nil && support.Running(it.Tool.State) {
				command = it.Tool.Subject.Text
			}
		}
		return command != ""
	})
	if command == "" {
		t.Fatal("no command is running")
	}
	return command
}

// commandAgent is an agent whose record holds the call its dialog asks
// about, and its recorded dialog.
type commandAgent struct {
	agent, screen, command, folder string
	profile                        func() sessiongen.Profile
	turn                           sessiongen.Turn
	key                            string
}

var commandAgents = []commandAgent{
	{"crush", "real-permission", "touch conformance-approval.txt", "/private/tmp/togo-conformance-", func() sessiongen.Profile { return &sessiongen.Crush{} },
		sessiongen.Turn{Tools: 1, Hook: &sessiongen.HookTurn{Pending: true}}, "d"},
}

// From the agent's own record and dialog to the key. A dialog that draws
// another command than the record holds, or another folder, gets none.
func TestACommandIsAnsweredFromItsRecordedCall(t *testing.T) {
	for _, a := range commandAgents {
		for _, name := range []string{"the same", "another command", "another folder"} {
			if name == "another folder" && a.folder == "" {
				continue
			}
			t.Run(a.agent+"/"+name, func(t *testing.T) {
				env := support.NewEnv(t, 10*time.Minute)
				if _, err := sessiongen.Write(env.Home, a.profile(), sessiongen.Script{Seed: 41, Start: env.Start, Cwd: env.Cwd, Turns: []sessiongen.Turn{{Say: 20}, a.turn}}); err != nil {
					t.Fatal(err)
				}
				r := newServedRig(t, env, a.agent)
				command, folder := r.runningCommand(t), env.Cwd
				switch name {
				case "another command":
					command += " > b"
				case "another folder":
					folder = "/elsewhere"
				}
				screen := redraw(t, r.recorded(a.agent, a.screen), a.command, command)
				if a.folder != "" {
					screen = drawFolder(t, screen, a.folder, folder)
				}
				r.showDialog(screen)
				live := name == "the same"
				q := r.open(t, func(q *workspace.Request, offered bool) bool {
					return q.Action.Command == command && (q.ResponseMode == "live") == live && offered == live
				})
				deny := ""
				for _, c := range q.Choices {
					if c.Role == workspace.RoleDeny {
						deny = c.ID
					}
				}
				got := r.submit(t, "k1", pick(q, deny))
				if keys := r.Term.KeysSent(); live && (got.State == "refused" || got.State == "withdrawn" || !slices.Equal(keys, []string{a.key})) || !live && (got.State != "refused" || len(keys) != 0) {
					t.Fatalf("%+v, keys %q", got, keys)
				}
			})
		}
	}
}

// drawFolder draws folder where Crush's box has its path, over as many
// rows as it takes.
func drawFolder(t *testing.T, screen, from, to string) string {
	t.Helper()
	rows := strings.Split(screen, "\n")
	for i, row := range rows {
		at := strings.Index(row, "│ Path "+from)
		if at < 0 {
			continue
		}
		left := row[:at]
		var out []string
		for n := 0; to != "" || n == 0; n++ {
			part := to[:min(len(to), 48)]
			to = to[len(part):]
			label := map[bool]string{true: "│ Path ", false: "│      "}[n == 0]
			out = append(out, left+label+part+strings.Repeat(" ", 52-len(part))+"│")
		}
		// The recorded path takes two rows.
		return strings.Join(slices.Concat(rows[:i], out, rows[i+2:]), "\n")
	}
	t.Fatalf("no path %q on the screen", from)
	return ""
}

// recordedPrompt is an agent that records its command prompt as a request
// of its own, written here by its generator, and its recorded dialog.
type recordedPrompt struct {
	agent, screen, command string
	profile                func() sessiongen.Profile
	choice, key            string
}

var recordedPrompts = []recordedPrompt{
	{"vibe", "real-permission-80", "touch x.txt", func() sessiongen.Profile { return &sessiongen.Vibe{} }, "Deny", "4"},
	{"goose", "real-permission", "make", func() sessiongen.Profile { return &sessiongen.Goose{} }, "Allow", "Enter"},
}

// From the agent's record of the prompt and its dialog to the key; none
// for a dialog that draws another command.
func TestAPromptIsAnsweredFromItsRecord(t *testing.T) {
	for _, a := range recordedPrompts {
		for _, live := range []bool{true, false} {
			t.Run(a.agent+map[bool]string{true: "/the same", false: "/another command"}[live], func(t *testing.T) {
				env := support.NewEnv(t, 10*time.Minute)
				if _, err := sessiongen.Write(env.Home, a.profile(), sessiongen.Script{Seed: 41, Start: env.Start, Cwd: env.Cwd,
					Turns: []sessiongen.Turn{{Say: 20}, {Tools: 1, Hook: &sessiongen.HookTurn{Approve: 1, Pending: true}}}}); err != nil {
					t.Fatal(err)
				}
				r := newServedRig(t, env, a.agent)
				command := ""
				r.SettleUntil(support.Quick, func(st enginetest.State) bool {
					for _, it := range support.Items(st, support.OfKind(harness.KindQuestion)) {
						if i := it.Question.Inspection; i != nil {
							command = i.Text
						}
					}
					return command != ""
				})
				drawn := command
				if !live {
					drawn += " > b"
				}
				rows := strings.Split(r.recorded(a.agent, a.screen), "\n")
				for i, row := range rows {
					// The chat above the dialog tells of the recorded command.
					if strings.HasPrefix(row, "│") || strings.Contains(row, "command") && !strings.HasPrefix(row, ">") {
						if strings.Contains(row, a.command) {
							rows[i] = redraw(t, row, a.command, drawn)
						}
					}
				}
				r.showDialog(strings.Join(rows, "\n"))
				q := r.open(t, func(q *workspace.Request, offered bool) bool {
					return q.Action.Command == command && (q.ResponseMode == "live") == live && offered == live && (live || q.Unanswerable == wantUnknown)
				})
				got := r.submit(t, "k1", pick(q, a.choice))
				if keys := r.Term.KeysSent(); live && (got.State == "refused" || got.State == "withdrawn" || !slices.Equal(keys, []string{a.key})) || !live && (got.State != "refused" || len(keys) != 0) {
					t.Fatalf("%+v, keys %q", got, keys)
				}
			})
		}
	}
}

// wantUnknown is what a request says whose dialog draws something else.
const wantUnknown = "The whole command is not known for certain here. Look at it and answer it in the terminal."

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
