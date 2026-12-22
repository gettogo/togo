package source

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// outside runs a lone session that reads desk.jsonl tentatively, by the
// first look or by an earlier helper's path-only record, and has a process
// outside its tree hold the file.
func outside(t *testing.T, ctx context.Context, recorded bool) (*fakeProcs, string, *collector) {
	env, h := lone(t)
	env.Agent, env.Vars[VarPaneCommand] = "kimi", "kimi"
	f := filepath.Join(h, "desk.jsonl")
	writeLine(t, f, `{"f":"d1"}`)
	if recorded {
		writeRecord(t, env, `{"path":"`+f+`"}`)
	}
	c := watch(ctx, folderSpec(h), env)
	c.wait(t, 1)
	procs := env.Procs.(*fakeProcs)
	procs.hold(f, 999)
	time.Sleep(5 * globEvery)
	return procs, f, c
}

// A process outside the session writes to the file read tentatively and
// closes it: closing alone delivers nothing of that, also when the write
// and the close fall between two looks, or when the other process held the
// file before the session read any of it. Evidence of the session's own
// still gives it the file, from its start.
func TestExclusiveOutsideWriterClosesTheFile(t *testing.T) {
	for _, recorded := range []bool{false, true} {
		name := "first look"
		if recorded {
			name = "path-only record"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			procs, f, c := outside(t, ctx, recorded)
			writeLine(t, f, `{"f":"d2"}`)
			time.Sleep(5 * globEvery)
			procs.hold(f)
			stays(t, c, 1, 30*globEvery, "after the other process closed the file")
			procs.hold(f, 100)
			if got := c.wait(t, 3); got[1] != `{"f":"d1"}` || got[2] != `{"f":"d2"}` {
				t.Fatalf("read %v once its own process held it", got)
			}
		})
		t.Run(name+", closed at once", func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			procs, f, c := outside(t, ctx, recorded)
			procs.mu.Lock()           // no look asks between the write and the close
			time.Sleep(2 * globEvery) // one that listed the folder waits to
			writeLine(t, f, `{"f":"d2"}`)
			delete(procs.holders, f)
			procs.mu.Unlock()
			stays(t, c, 1, 30*globEvery, "after the write and the close")
			writeLine(t, f, `{"f":"d3"}`) // the session's own, while alone
			c.wait(t, 4)
		})
	}
	t.Run("held from the first look", func(t *testing.T) {
		env, h := lone(t)
		env.Agent, env.Vars[VarPaneCommand] = "kimi", "kimi"
		f := filepath.Join(h, "desk.jsonl")
		writeLine(t, f, `{"f":"d1"}`)
		procs := env.Procs.(*fakeProcs)
		procs.hold(f, 999)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		c := watch(ctx, folderSpec(h), env)
		time.Sleep(5 * globEvery)
		procs.hold(f)
		none(t, 30*globEvery, "a file another process held", c)
	})
}

// One that only read the file changed nothing: once it closes it, the
// session goes on with what it showed.
func TestExclusiveOutsideReaderClosesTheFile(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	procs, f, c := outside(t, ctx, false)
	procs.hold(f)
	if got := c.wait(t, 2); got[1] != `{"f":"d1"}` {
		t.Fatalf("read %v", got)
	}
}

// pass waits until n more looks ended.
func (f *fakeProcs) pass(t *testing.T, n int) {
	t.Helper()
	count := func() int {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.looks
	}
	// One more: a look counts when it begins.
	for want, end := count()+n+1, time.Now().Add(10*time.Second); count() < want; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no more looks")
		}
	}
}

// A lookup of holders that fails says nothing: the other process holds the
// file still, and what it wrote before the next good lookup is its own.
func TestExclusiveFailedLookupKeepsTheHold(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	procs, f, c := outside(t, ctx, false)
	procs.mu.Lock()
	procs.holdErr = errNoList
	procs.mu.Unlock()
	procs.pass(t, 3)
	procs.mu.Lock()
	time.Sleep(2 * globEvery)
	writeLine(t, f, `{"f":"d2"}`)
	procs.holdErr = nil
	delete(procs.holders, f)
	procs.mu.Unlock()
	stays(t, c, 1, 30*globEvery, "after the lookup worked again")
	writeLine(t, f, `{"f":"d3"}`) // the session's own, while alone
	c.wait(t, 4)
}

// The hold ends with the file: a new one under its name, long after it was
// deleted, is the session's when written while alone.
func TestExclusiveNewFileWhereAHeldOneWas(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	procs, f, c := outside(t, ctx, false)
	if err := os.Remove(f); err != nil {
		t.Fatal(err)
	}
	procs.hold(f)
	procs.pass(t, 5)
	stays(t, c, 1, 5*globEvery, "with the file gone")
	writeLine(t, f, `{"f":"n1"}`)
	if got := c.wait(t, 2); got[1] != `{"f":"n1"}` {
		t.Fatalf("read %v", got)
	}
}
