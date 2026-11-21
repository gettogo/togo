package sessions

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

func TestFirstOpenAfterRestartContainsHistory(t *testing.T) {
	for _, agent := range []struct {
		name    string
		profile sessiongen.Profile
	}{
		{"omp", &sessiongen.OMP{TTY: "ttys042"}},
		{"claude", &sessiongen.Claude{}},
		{"codex", &sessiongen.Codex{}},
	} {
		t.Run(agent.name, func(t *testing.T) {
			env := support.NewEnv(t, time.Hour)
			turns := make([]sessiongen.Turn, 100)
			for i := range turns {
				turns[i] = sessiongen.Turn{Say: 48, Tools: 2, Output: 2000}
			}
			layout, err := sessiongen.Write(env.Home, agent.profile, sessiongen.Script{
				Seed: 169, Start: env.Start, Cwd: env.Cwd, Turns: turns,
			})
			if err != nil {
				t.Fatal(err)
			}
			r := env.Rig(t, agent.name)
			if agent.name == "claude" {
				claudeStart(r, layout.Main(), "startup")
			}
			r.SettleUntil(30*time.Second, enginetest.Has(layout.Truth.Last))
			r.Stop()
			first := r.Start()
			if len(first.Items) == 0 || first.Cursor == 0 {
				t.Fatalf("first open treated a known conversation as empty: items=%d cursor=%d more=%v", len(first.Items), first.Cursor, first.More)
			}
		})
	}
}
