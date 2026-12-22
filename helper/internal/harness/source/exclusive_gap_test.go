package source

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

func (f *fakeProcs) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

var errNoList = errors.New("no process list")

// gapped is a lone Kimi session, watched since before its folder had a file.
func gapped(t *testing.T, ctx context.Context) (harness.Env, string, *collector) {
	env, h := lone(t)
	env.Agent, env.Vars[VarPaneCommand] = "kimi", "kimi"
	c := watch(ctx, folderSpec(h), env)
	time.Sleep(5 * globEvery)
	return env, h, c
}

// A lone agent's only write falls on looks whose process list failed. The
// next good look reads it, as a first look would: not proven until its next
// write. The same when the very first looks failed.
func TestExclusiveFileWrittenInAGapIsRead(t *testing.T) {
	for _, first := range []bool{false, true} {
		name := "after good looks"
		if first {
			name = "from the first look"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			env, h := lone(t)
			env.Agent, env.Vars[VarPaneCommand] = "kimi", "kimi"
			procs := env.Procs.(*fakeProcs)
			if first {
				procs.fail(errNoList)
			}
			c := watch(ctx, folderSpec(h), env)
			time.Sleep(5 * globEvery)
			procs.fail(errNoList)
			time.Sleep(3 * globEvery)
			f := filepath.Join(h, "wire.jsonl")
			writeLine(t, f, `{"f":"d1"}`)
			none(t, 5*globEvery, "during the gap", c)
			procs.fail(nil)
			c.wait(t, 1)
			if _, rec := followed(env); rec == proven {
				t.Fatal("a file written in the gap was saved as proven")
			}
			writeLine(t, f, `{"f":"d2"}`)
			c.wait(t, 2)
			for end := time.Now().Add(time.Second); ; time.Sleep(globEvery) {
				if _, rec := followed(env); rec == proven {
					break
				}
				if time.Now().After(end) {
					t.Fatal("the next write while alone did not prove the file")
				}
			}
		})
	}
}

// A short agent the person started by hand ran inside the gap: its file is
// never proven, and the session's own first write takes over from it.
func TestExclusiveShortAgentInAGapIsNeverProven(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	env, h, c := gapped(t, ctx)
	procs := env.Procs.(*fakeProcs)
	procs.fail(errNoList)
	time.Sleep(3 * globEvery)
	writeLine(t, filepath.Join(h, "short.jsonl"), `{"f":"s1"}`)
	procs.fail(nil)
	time.Sleep(10 * globEvery)
	if p, rec := followed(env); rec == proven {
		t.Fatalf("%s was saved as proven", p)
	}
	own := filepath.Join(h, "own.jsonl")
	writeLine(t, own, `{"f":"o1"}`)
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(globEvery) {
		if p, rec := followed(env); rec == proven && p == own {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the session's own file did not take over")
		}
	}
	if got := c.wait(t, 1); got[len(got)-1] != `{"f":"o1"}` {
		t.Fatalf("read %v", got)
	}
}

// What a gap leaves unread: a file while the session follows one, a file
// of a neighbour known before the gap or watched during it, and one that
// lay there before the gap.
func TestExclusiveGapGivesNoOthersFile(t *testing.T) {
	t.Run("over a followed file", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		env, h, c := gapped(t, ctx)
		writeLine(t, filepath.Join(h, "own.jsonl"), `{"f":"o1"}`)
		c.wait(t, 1)
		env.Procs.(*fakeProcs).fail(errNoList)
		time.Sleep(3 * globEvery)
		writeLine(t, filepath.Join(h, "other.jsonl"), `{"f":"x1"}`)
		env.Procs.(*fakeProcs).fail(nil)
		stays(t, c, 1, 20*globEvery, "after the gap")
	})
	t.Run("a neighbour before the gap", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		env, h, c := gapped(t, ctx)
		procs := env.Procs.(*fakeProcs)
		procs.setOthers(env.Cwd, true)
		time.Sleep(5 * globEvery)
		procs.fail(errNoList)
		writeLine(t, filepath.Join(h, "b.jsonl"), `{"f":"b1"}`)
		time.Sleep(3 * globEvery)
		procs.setOthers(env.Cwd, false)
		procs.fail(nil)
		none(t, 20*globEvery, "a known neighbour's file", c)
	})
	t.Run("a neighbour's watch in the gap", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		env, h, c := gapped(t, ctx)
		env.Procs.(*fakeProcs).fail(errNoList)
		time.Sleep(3 * globEvery)
		dir := presenceKey(h)
		arrive(dir, "s_gapother01")
		writeLine(t, filepath.Join(h, "b.jsonl"), `{"f":"b1"}`)
		leave(dir, "s_gapother01")
		env.Procs.(*fakeProcs).fail(nil)
		none(t, 20*globEvery, "a watched neighbour's file", c)
	})
	t.Run("a file left before the gap", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		env, h, c := gapped(t, ctx)
		procs := env.Procs.(*fakeProcs)
		procs.setOthers(env.Cwd, true)
		time.Sleep(3 * globEvery)
		writeLine(t, filepath.Join(h, "b.jsonl"), `{"f":"b1"}`)
		time.Sleep(5 * globEvery)
		procs.setOthers(env.Cwd, false)
		time.Sleep(5 * globEvery)
		procs.fail(errNoList)
		time.Sleep(5 * globEvery)
		procs.fail(nil)
		none(t, 20*globEvery, "a file from before the gap", c)
	})
}
