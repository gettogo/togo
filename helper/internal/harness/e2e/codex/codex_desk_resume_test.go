package codex

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness/coverage"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

// Codex 0.167.0 broadcasts this goal snapshot after a warm desk resume.
// The loaded list stays unchanged and the terminal starts no new turn.
func TestCodexDeskResumeOfALoadedThreadMovesAtOnce(t *testing.T) {
	coverage.Covers(t, "generated", "codex/lifecycle/resume")
	c := codexStart(t, 194, nil, sessiongen.Turn{Say: 20})
	initial := support.SettleUntil(c.r, 1)
	c.add(t, sessiongen.Turn{New: true, Say: 10})
	alpha := c.p.Thread()
	a := c.r.SettleUntil(support.Quick, func(st enginetest.State) bool {
		return st.Epoch != initial.Epoch && len(support.Items(st, isPrompt)) == 1
	})
	alphaPrompt := support.Items(a, isPrompt)[0].User.Text
	c.add(t, sessiongen.Turn{New: true, Say: 10})
	b := c.r.SettleUntil(support.Quick, func(st enginetest.State) bool {
		return st.Epoch != a.Epoch && len(support.Items(st, isPrompt)) == 1 && !st.Mission.Summary.Working
	})
	if prompt := support.Items(b, isPrompt)[0].User.Text; prompt == alphaPrompt {
		t.Fatalf("alpha and beta have the same prompt %q", prompt)
	}
	raw, err := os.ReadFile("testdata/desk-resume-0167.json")
	if err != nil {
		t.Fatal(err)
	}
	var frame sessiongen.CodexMsg
	if err := json.Unmarshal([]byte(strings.ReplaceAll(string(raw), "00000000-0000-7000-8000-00000000000a", alpha)), &frame); err != nil {
		t.Fatal(err)
	}
	c.p.Resume(alpha)
	c.s.Append(frame)
	c.r.SettleUntil(support.Quick, func(st enginetest.State) bool {
		prompts := support.Items(st, isPrompt)
		return st.Epoch != b.Epoch && len(prompts) == 1 && prompts[0].User.Text == alphaPrompt
	})
	if got := c.compactThread(t); got != alpha {
		t.Fatalf("helper actions still target %s, want resumed thread %s", got, alpha)
	}
}
