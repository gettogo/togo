package dispatch

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// Commands answered in the dialogs recorded from the agents that take keys
// only, through the approval store itself.

type screenAgent struct {
	agent, screen, command string
	// allow and deny are the choices and the keys they type.
	allow, deny       string
	allowKey, denyKey string
	// row is the drawn row of the command, and more the one under it when
	// the command goes on.
	row, more string
}

var screenAgents = []screenAgent{
	{agent: "copilot", screen: "real-run-command-80x24", command: "touch probe.txt", allow: "1", deny: "3", allowKey: "1", denyKey: "3",
		row: "│ │ touch probe.txt                                                          │ │\n", more: "│ │ && rm -rf ~/work                                                         │ │\n"},
	{agent: "cursor", screen: "real-run-command", command: "npm test -- test/users.test.ts", allow: "1", deny: "4", allowKey: "y", denyKey: "n",
		row: " $  npm test -- test/users.test.ts in .\n", more: "    && rm -rf ~/work\n"},
	{agent: "kimi", screen: "real-run-command", command: "make", allow: "1", deny: "3", allowKey: "1", denyKey: "3",
		row: "   $ make\n", more: "     && rm -rf ~/work\n"},
	{agent: "crush", screen: "real-permission", command: "touch conformance-approval.txt", allow: "1", deny: "3", allowKey: "a", denyKey: "d",
		row: "│   touch conformance-approval.txt                         │\n", more: "                    │   && rm -rf ~/work                                       │\n"},
}

func (a screenAgent) recorded(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "detect", "testdata", a.agent, a.screen+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// swap changes the last place from is drawn: the dialog, not the chat
// above it.
func swap(t *testing.T, screen, from, to string) string {
	t.Helper()
	at := strings.LastIndex(screen, from)
	if at < 0 {
		t.Fatalf("%q is not on the screen", from)
	}
	return screen[:at] + to + screen[at+len(from):]
}

func (a screenAgent) rig(t *testing.T) *typedRig {
	t.Helper()
	r := newTypedRigAs(t, a.agent, 0, a.recorded(t), func(*approval.Store) {})
	if r.request.Action.Command != a.command || !r.request.Action.Whole() {
		t.Fatalf("the person was shown %+v", r.request.Action)
	}
	return r
}

func TestAScreenAgentsCommandIsAnsweredOnce(t *testing.T) {
	for _, a := range screenAgents {
		for choice, key := range map[string]string{a.allow: a.allowKey, a.deny: a.denyKey} {
			r := a.rig(t)
			wantState(t, r.answer(t, "k1", choice), "accepted", "")
			wantTyped(t, r.pane.keys(), key)
			r.answer(t, "k1", choice)
			wantTyped(t, r.pane.keys(), key)
		}
	}
}

// Tries to have a key land on something the person did not see.
func TestAScreenAgentsAnswerThatMustNotGo(t *testing.T) {
	for _, a := range screenAgents {
		other := strings.Replace(a.command, a.command[:1], "z", 1)
		for name, screen := range map[string]string{
			"another command":       swap(t, a.recorded(t), a.row, strings.Replace(a.row, a.command, other, 1)),
			"the command goes on":   swap(t, a.recorded(t), a.row, a.row+a.more),
			"the command is cut":    swap(t, a.recorded(t), a.row, strings.Replace(a.row, a.command, a.command[:len(a.command)-1]+"…", 1)),
			"the agent has gone on": "❯ ",
		} {
			t.Run(a.agent+"/"+name, func(t *testing.T) {
				r := a.rig(t)
				r.svc.beforeCall = func() { r.pane.show(screen) }
				r.answer(t, "k1", a.allow)
				wantState(t, r.receipt(t, "k1"), "withdrawn", approval.TypedPromptGone)
				wantTyped(t, r.pane.keys())
			})
		}
		t.Run(a.agent+"/asked anew under a new request", func(t *testing.T) {
			r := a.rig(t)
			first := r.request
			r.pane.show("")
			r.apr.PromptGone(t.Context(), answerSession)
			r.pane.show(a.recorded(t))
			if second := r.open(t); second == r.native {
				t.Fatal("the second dialog reused the first request")
			}
			r.request = first
			if got := r.answer(t, "k1", a.allow); got.State != "refused" {
				t.Fatalf("a stale answer: %+v", got)
			}
			wantTyped(t, r.pane.keys())
		})
		t.Run(a.agent+"/two devices", func(t *testing.T) {
			r := a.rig(t)
			var wg sync.WaitGroup
			states := make([]workspace.Receipt, 2)
			for i, choice := range []string{a.allow, a.deny} {
				wg.Go(func() {
					q := r.request
					states[i], _ = r.svc.Command(context.Background(), "owner", choice, store.Answer{ConversationID: "chat", Generation: "g", RunID: q.RunID,
						RequestID: q.ID, RequestRev: q.Rev, ChoiceID: choice})
				})
			}
			wg.Wait()
			keys := r.pane.keys()
			if len(keys) != 1 || (states[0].State == "accepted") == (states[1].State == "accepted") {
				t.Fatalf("keys %q, receipts %+v", keys, states)
			}
			want := a.allowKey
			if states[1].State == "accepted" {
				want = a.denyKey
			}
			wantTyped(t, keys, want)
		})
	}
}
