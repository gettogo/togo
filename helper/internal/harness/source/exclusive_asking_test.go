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
		time.Sleep(5 * globEvery)
		procs.onAsking(t, func() {
			writeLine(t, filepath.Join(h, "b.jsonl"), `{"f":"b1"}`)
			procs.setOthers(env.Cwd, false)
		})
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
		time.Sleep(5 * globEvery)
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
		stays(t, c, 1, 20*globEvery, "after the gap")
	})
}
