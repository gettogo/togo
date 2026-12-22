package source

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// With neighbours of the kind in the folder all the time nothing is ever
// guessed, yet each session gets its own words, and none of another's, on
// its own evidence: the file the helper started its agent on, the one its
// pane names, or the one its process holds.
func TestExclusiveOwnWordsWithANeighbourAlwaysActive(t *testing.T) {
	for _, tc := range []struct {
		name string
		give func(env harness.Env, own string)
	}{
		{"the launch file", func(env harness.Env, own string) { env.Vars[VarLaunchFile] = own }},
		{"the pane's command", func(env harness.Env, own string) { env.Vars[VarPaneCommand] = "pi --session " + own }},
		{"its process holds it", func(env harness.Env, own string) { env.Procs.(*fakeProcs).hold(own, 100) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, envB, h := neighbours(t)
			own, other := filepath.Join(h, "own.jsonl"), filepath.Join(h, "other.jsonl")
			tc.give(env, own)
			envB.Vars[VarLaunchFile] = other
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a, b := watch(ctx, folderSpec(h), env), watch(ctx, folderSpec(h), envB)
			time.Sleep(3 * globEvery)
			for i, line := range []string{"1", "2", "3"} {
				writeLine(t, other, `{"f":"b`+line+`"}`)
				writeLine(t, own, `{"f":"a`+line+`"}`)
				if got := a.wait(t, i+1); got[i] != `{"f":"a`+line+`"}` {
					t.Fatalf("A read %v", got)
				}
				if got := b.wait(t, i+1); got[i] != `{"f":"b`+line+`"}` {
					t.Fatalf("B read %v", got)
				}
			}
			stays(t, a, 3, 10*globEvery, "A beside B")
			stays(t, b, 3, 10*globEvery, "B beside A")
		})
	}
}
