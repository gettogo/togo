package source

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// onAsking runs f within the next look, between its listing of the folder
// and the answer to whether another agent works there.
func (p *fakeProcs) onAsking(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	p.mu.Lock()
	p.asking = func() { defer close(done); f() }
	p.mu.Unlock()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("no look asked")
	}
}

// A file written after a look listed the folder, and before that look was
// told the session is alone, was not written while it was alone: a
// neighbour that wrote it has just ended, or wrote it in a gap.
func TestExclusiveFileWrittenWhileALookAsks(t *testing.T) {
	t.Run("a neighbour's last write", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		env, h := lone(t)
		procs := env.Procs.(*fakeProcs)
		procs.others[env.Cwd] = true
		c := watch(ctx, folderSpec(h), env)
		procs.pass(t, 2) // the neighbour was seen
		procs.onAsking(t, func() {
			writeLine(t, filepath.Join(h, "b.jsonl"), `{"f":"b1"}`)
			procs.setOthers(env.Cwd, false)
		})
		procs.pass(t, 2) // looks that find the session alone
		none(t, 20*globEvery, "a neighbour's file", c)
		// The session's own is still read.
		writeLine(t, filepath.Join(h, "own.jsonl"), `{"f":"o1"}`)
		if got := c.wait(t, 1); got[0] != `{"f":"o1"}` {
			t.Fatalf("read %v", got)
		}
	})
	t.Run("the end of a gap, over a followed file", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		env, h := lone(t)
		procs := env.Procs.(*fakeProcs)
		c := watch(ctx, folderSpec(h), env)
		procs.pass(t, 2)
		writeLine(t, filepath.Join(h, "own.jsonl"), `{"f":"o1"}`)
		c.wait(t, 1)
		procs.mu.Lock()
		procs.err = context.DeadlineExceeded
		procs.mu.Unlock()
		procs.onAsking(t, func() {}) // one look fails
		procs.onAsking(t, func() {
			writeLine(t, filepath.Join(h, "other.jsonl"), `{"f":"x1"}`)
			procs.mu.Lock()
			procs.err = nil
			procs.mu.Unlock()
		})
		procs.pass(t, 2)
		stays(t, c, 1, 20*globEvery, "after the gap")
	})
}

// The session's only write comes right after the look that found it alone
// anew, before the next: it is read, and the neighbour's last write, made
// as that look asked, still is not.
func TestExclusiveOwnWriteRightAfterANeighbourEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	env, h := lone(t)
	procs := env.Procs.(*fakeProcs)
	procs.others[env.Cwd] = true
	// A file every look asks about, so that the hook below runs in the look
	// that finds the session alone, and not in the one after.
	writeLine(t, filepath.Join(h, "old.jsonl"), `{"f":"old"}`)
	c := watch(ctx, folderSpec(h), env)
	procs.pass(t, 2) // the neighbour was seen
	procs.onAsking(t, func() {
		writeLine(t, filepath.Join(h, "b.jsonl"), `{"f":"b1"}`)
		procs.mu.Lock()
		procs.others[env.Cwd] = false
		asked := procs.looks + 1
		procs.holding = func() {
			procs.mu.Lock()
			same := procs.looks == asked
			procs.mu.Unlock()
			if !same {
				t.Error("the write came in a later look")
			}
			writeLine(t, filepath.Join(h, "own.jsonl"), `{"f":"o1"}`)
		}
		procs.mu.Unlock()
	})
	if got := c.wait(t, 1); got[0] != `{"f":"o1"}` {
		t.Fatalf("read %v", got)
	}
	procs.pass(t, 2)
	stays(t, c, 1, 20*globEvery, "after the session's own write")
}

// A lone session's only write at the end of a gap, as the look that ends
// it asks, is read: not as proven, as anything written in a gap.
func TestExclusiveOwnWriteAsAGapEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	env, h, c := gapped(t, ctx)
	procs := env.Procs.(*fakeProcs)
	procs.fail(errNoList)
	procs.pass(t, 2)
	procs.onAsking(t, func() {
		writeLine(t, filepath.Join(h, "wire.jsonl"), `{"f":"d1"}`)
		procs.fail(nil)
	})
	c.wait(t, 1)
	if _, rec := followed(env); rec == proven {
		t.Fatal("a file written in the gap was saved as proven")
	}
}

// Another session's watch comes, sees its agent write a file, and goes or
// stays, all as the look that ends a gap asks: the interval was not the
// session's alone, and the file is not taken, tentatively either. What the
// session writes once it is alone again is.
func TestExclusiveWatchSeenWhileALookAsks(t *testing.T) {
	const other = "s_gapother01"
	for _, stays := range []bool{false, true} {
		name := "comes and goes"
		if stays {
			name = "stays past the look"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			env, h, c := gapped(t, ctx)
			procs, dir := env.Procs.(*fakeProcs), presenceKey(h)
			procs.fail(errNoList)
			procs.pass(t, 2)
			procs.onAsking(t, func() {
				arrive(dir, other)
				writeLine(t, filepath.Join(h, "b.jsonl"), `{"f":"b1"}`)
				procs.mu.Lock()
				procs.err = nil
				if stays { // until after everything this look lists
					procs.holding = func() { leave(dir, other) }
				}
				procs.mu.Unlock()
				if !stays {
					leave(dir, other)
				}
			})
			procs.pass(t, 3)
			if n := count(c); n != 0 {
				t.Fatalf("%d records of another session's file", n)
			}
			writeLine(t, filepath.Join(h, "own.jsonl"), `{"f":"o1"}`)
			if got := c.wait(t, 1); got[0] != `{"f":"o1"}` {
				t.Fatalf("read %v", got)
			}
		})
	}
}
