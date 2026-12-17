package source

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The launch path is read wherever it falls among more files than a look
// lists: an old conversation resumed in a folder of many.
func TestExclusiveLaunchPathBeyondTheList(t *testing.T) {
	env, h := lone(t)
	x := filepath.Join(h, "x.jsonl")
	env.Vars[VarPaneCommand] = "pi --session " + x
	old := time.Now().Add(-time.Hour)
	for i := 0; i <= MaxGlobFiles; i++ {
		p := filepath.Join(h, fmt.Sprintf("old%03d.jsonl", i))
		writeLine(t, p, `{"f":"old"}`)
		at := old.Add(-time.Duration(i) * time.Minute)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	writeLine(t, x, `{"f":"x1"}`)
	if err := os.Chtimes(x, old.Add(-24*time.Hour), old.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := watch(ctx, folderSpec(h), env)
	if got := c.wait(t, 1); got[0] != `{"f":"x1"}` {
		t.Fatalf("read %v", got)
	}
}

// A file the session's process held once and let go of no longer stands
// in the way of its /new.
func TestExclusiveHeldOnceThenNew(t *testing.T) {
	env, h := testEnv(t)
	env.SessionID, env.Agent = "s_heldonce01", "pi"
	env.Vars["created"] = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	env.Vars["togo_home"] = filepath.Join(h, ".togo")
	procs := &fakeProcs{tree: []int{100}}
	env.Procs = procs
	first, second := filepath.Join(h, stamped(time.Now().Add(-55*time.Second), "first")), filepath.Join(h, "second.jsonl")
	writeLine(t, first, `{"f":"a1"}`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &collector{}
	go func() { _ = File{kind: "jsonl"}.Watch(ctx, exclusiveSpec(), env, c.emit) }()
	c.wait(t, 1)
	procs.hold(first, 100)
	time.Sleep(5 * globEvery)
	procs.hold(first)
	time.Sleep(5 * globEvery)
	writeLine(t, second, `{"f":"b1"}`) // the /new
	if got := c.wait(t, 2); got[1] != `{"f":"b1"}` {
		t.Fatalf("read %v", got)
	}
}

// What a tentative file grows by waits for the next judgement: here it
// finds another process holding the file, and nothing more is read.
func TestExclusiveTentativeGrowthWaitsForJudgement(t *testing.T) {
	env, h := lone(t)
	env.Agent, env.Vars[VarPaneCommand] = "kimi", "kimi"
	f := filepath.Join(h, "desk.jsonl")
	writeLine(t, f, `{"f":"d1"}`)
	ctx, cancel := context.WithCancel(withTuning(context.Background(), tuning{glob: time.Second, poll: 20 * time.Millisecond}))
	defer cancel()
	c := watch(ctx, folderSpec(h), env)
	c.wait(t, 1)
	env.Procs.(*fakeProcs).hold(f, 999)
	writeLine(t, f, `{"f":"d2"}`)
	stays(t, c, 1, 2500*time.Millisecond, "a tentative file's growth before a judgement")
}

// A neighbour's watch that arrives, sees its agent write a file and
// leaves between two looks ends the session's alone interval: the file
// is not taken for its own.
func TestExclusiveNeighbourBetweenTwoLooks(t *testing.T) {
	envA, envB, h := neighbours(t)
	envA.Procs.(*fakeProcs).setOthers(envA.Cwd, false)
	envB.Procs.(*fakeProcs).setOthers(envA.Cwd, false)
	tuned := withTuning(context.Background(), tuning{glob: time.Second, poll: 20 * time.Millisecond})
	ctx, cancel := context.WithCancel(tuned)
	defer cancel()
	a := watch(ctx, folderSpec(h), envA)
	time.Sleep(100 * time.Millisecond)
	bctx, bcancel := context.WithCancel(tuned)
	watch(bctx, folderSpec(h), envB)
	time.Sleep(100 * time.Millisecond)
	writeLine(t, filepath.Join(h, "b.jsonl"), `{"f":"b1"}`)
	time.Sleep(100 * time.Millisecond)
	bcancel()
	none(t, 3*time.Second, "A", a)
}
