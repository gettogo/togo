package source

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A file given to another session on evidence is never delivered again,
// not even what is written at once, before the next look.
func TestExclusiveNothingDeliveredAfterAHandOver(t *testing.T) {
	for _, released := range []bool{false, true} {
		t.Run(fmt.Sprint("released=", released), func(t *testing.T) {
			env, h := lone(t)
			y := filepath.Join(h, "y.jsonl")
			writeLine(t, y, `{"f":"y1"}`)
			writeRecord(t, env, `{"path":"`+y+`"}`)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c := watch(ctx, folderSpec(h), env)
			c.wait(t, 1)
			if !claimSure("s_ruleother1", y) {
				t.Fatal("evidence for another session refused")
			}
			if released {
				// The other session lets go before this one looks again.
				releaseClaim("s_ruleother1", y)
			}
			writeLine(t, y, `{"f":"y2"}`)
			stays(t, c, 1, 20*globEvery, "after the hand-over")
		})
	}
}

// The file followed tentatively is judged again at every look: one
// another process starts to hold is let go, not proven by its next write.
func TestExclusiveTentativeFileHeldByAnotherProcessIsLetGo(t *testing.T) {
	env, h := lone(t)
	env.Agent, env.Vars[VarPaneCommand] = "kimi", "kimi"
	f := filepath.Join(h, "desk.jsonl")
	writeLine(t, f, `{"f":"d1"}`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := watch(ctx, folderSpec(h), env)
	c.wait(t, 1)
	env.Procs.(*fakeProcs).hold(f, 999)
	time.Sleep(3 * globEvery)
	writeLine(t, f, `{"f":"d2"}`)
	stays(t, c, 1, 20*globEvery, "a file another process holds")
	if _, rec := followed(env); rec == proven {
		t.Fatal("a file another process holds was saved as the session's")
	}
}

// ...and one its own process starts to hold is its own, also once a
// neighbour of the kind works in the folder.
func TestExclusiveTentativeFileHeldByItsOwnProcessIsProven(t *testing.T) {
	env, h := lone(t)
	env.Agent, env.Vars[VarPaneCommand] = "kimi", "kimi"
	f := filepath.Join(h, "desk.jsonl")
	writeLine(t, f, `{"f":"d1"}`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := watch(ctx, folderSpec(h), env)
	c.wait(t, 1)
	env.Procs.(*fakeProcs).setOthers(env.Cwd, true)
	env.Procs.(*fakeProcs).hold(f, 100)
	time.Sleep(3 * globEvery)
	writeLine(t, f, `{"f":"d2"}`)
	c.wait(t, 2)
	if _, rec := followed(env); rec != proven {
		t.Fatal("the file its own process holds was not proven")
	}
}

// More files than a look lists: one that comes into the list because a
// newer one was deleted did not appear, and an idle launched session
// keeps its file.
func TestExclusiveFileBeyondTheListDidNotAppear(t *testing.T) {
	env, h := lone(t)
	x := filepath.Join(h, "x.jsonl")
	env.Vars[VarPaneCommand] = "pi --session " + x
	old := time.Now().Add(-time.Hour)
	var files []string
	for i := 0; i <= MaxGlobFiles; i++ {
		p := filepath.Join(h, fmt.Sprintf("old%03d.jsonl", i))
		writeLine(t, p, `{"f":"old"}`)
		at := old.Add(-time.Duration(i) * time.Minute)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
		files = append(files, p)
	}
	writeLine(t, x, `{"f":"x1"}`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := watch(ctx, folderSpec(h), env)
	c.wait(t, 1)
	time.Sleep(3 * globEvery)
	if err := os.Remove(files[0]); err != nil {
		t.Fatal(err)
	}
	stays(t, c, 1, 20*globEvery, "after a file came into the list")
	if p, _ := followed(env); p != x {
		t.Fatalf("the session follows %q, want its launch file", p)
	}
}
