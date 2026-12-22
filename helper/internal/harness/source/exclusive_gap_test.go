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

// neighbourly has another agent of the kind work in the folder for some
// looks, and write line to f meanwhile.
func neighbourly(t *testing.T, env harness.Env, f, line string) {
	t.Helper()
	procs := env.Procs.(*fakeProcs)
	procs.setOthers(env.Cwd, true)
	procs.pass(t, 3)
	writeLine(t, f, line)
	procs.pass(t, 3)
	procs.setOthers(env.Cwd, false)
}

// A file read tentatively is read only as it was while the session was
// alone. What is written while a known neighbour works in the folder is
// not read once the neighbour ends, however the file was taken; the
// session's own next write gives it the file.
func TestExclusiveTentativeFileStopsAtANeighbour(t *testing.T) {
	for _, how := range []string{"a gap", "the first look", "a path-only record"} {
		t.Run(how, func(t *testing.T) {
			env, h := lone(t)
			env.Agent, env.Vars[VarPaneCommand] = "kimi", "kimi"
			f := filepath.Join(h, "wire.jsonl")
			procs := env.Procs.(*fakeProcs)
			switch how {
			case "a gap":
				procs.fail(errNoList)
			case "a path-only record":
				writeRecord(t, env, `{"path":"`+f+`"}`)
				writeLine(t, f, `{"f":"d1"}`)
			default:
				writeLine(t, f, `{"f":"d1"}`)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c := watch(ctx, folderSpec(h), env)
			if how == "a gap" {
				procs.pass(t, 3)
				writeLine(t, f, `{"f":"d1"}`)
				procs.pass(t, 3)
				procs.fail(nil)
			}
			c.wait(t, 1)
			neighbourly(t, env, f, `{"f":"d2"}`)
			stays(t, c, 1, 30*globEvery, "after the neighbour ended")
			if _, rec := followed(env); rec == proven {
				t.Fatal("the neighbour's write proved the file")
			}
			writeLine(t, f, `{"f":"d3"}`)
			c.wait(t, 3)
		})
	}
}

// A file written in a gap while the session follows another is refused.
// Once the session loses its own, it is taken only as it was then, not with
// what a neighbour wrote to it since.
func TestExclusiveRefusedGapFileIsNotTakenLater(t *testing.T) {
	for _, written := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		env, h, c := gapped(t, ctx)
		procs := env.Procs.(*fakeProcs)
		own, other := filepath.Join(h, "own.jsonl"), filepath.Join(h, "other.jsonl")
		writeLine(t, own, `{"f":"o1"}`)
		c.wait(t, 1)
		procs.fail(errNoList)
		procs.pass(t, 3)
		writeLine(t, other, `{"f":"x1"}`)
		procs.pass(t, 3)
		procs.fail(nil)
		procs.pass(t, 3)
		if written {
			neighbourly(t, env, other, `{"f":"x2"}`)
			procs.pass(t, 3)
		}
		if !claimSure("s_gapother02", own) {
			t.Fatal("evidence for another session refused")
		}
		if written {
			stays(t, c, 1, 30*globEvery, "after the session lost its file")
		} else if got := c.wait(t, 2); got[1] != `{"f":"x1"}` {
			t.Fatalf("read %v", got)
		}
		cancel()
	}
}

// A second gap: what the lone session wrote to its tentative file in it is
// read, as in the first.
func TestExclusiveTentativeFileGrowsAcrossAGap(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	env, h, c := gapped(t, ctx)
	procs, f := env.Procs.(*fakeProcs), filepath.Join(h, "wire.jsonl")
	for i, line := range []string{`{"f":"d1"}`, `{"f":"d2"}`} {
		procs.fail(errNoList)
		procs.pass(t, 3)
		writeLine(t, f, line)
		procs.pass(t, 3)
		procs.fail(nil)
		c.wait(t, i+1)
	}
	if _, rec := followed(env); rec == proven {
		t.Fatal("writes in a gap proved the file")
	}
}
