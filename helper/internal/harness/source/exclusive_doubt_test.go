package source

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// folderSpec is the exclusive glob of one test's own folder, so sessions
// of other tests never count as neighbours.
func folderSpec(h string) harness.SourceSpec {
	return sspec("t", map[string]any{"glob": filepath.Join(h, "*.jsonl"), "follow": true, "exclusive": true})
}

func namedSpec(path string) harness.SourceSpec {
	return sspec("t", map[string]any{"glob": path, "follow": true, "exclusive": true})
}

// neighbours are two sessions of one agent in one folder, A started
// before B, with another agent of the kind in the folder as each sees it
// and nobody holding a file open.
func neighbours(t *testing.T) (envA, envB harness.Env, home string) {
	envA, home = testEnv(t)
	envA.SessionID, envA.Agent = "s_doubtaaaa1", "omp"
	envA.Vars["created"] = time.Now().Add(-2 * time.Second).UTC().Format(time.RFC3339)
	envA.Vars["togo_home"] = filepath.Join(home, ".togo")
	envA.Procs = &fakeProcs{tree: []int{100}, others: map[string]bool{envA.Cwd: true}}
	envB = envA
	envB.Vars = map[string]string{VarHome: home, "togo_home": filepath.Join(home, ".togo"),
		"created": time.Now().Add(-time.Second).UTC().Format(time.RFC3339)}
	envB.SessionID = "s_doubtbbbb1"
	envB.Procs = &fakeProcs{tree: []int{200}, others: map[string]bool{envA.Cwd: true}}
	return envA, envB, home
}

func watch(ctx context.Context, spec harness.SourceSpec, env harness.Env) *collector {
	c := &collector{}
	go func() { _ = File{kind: "jsonl"}.Watch(ctx, spec, env, c.emit) }()
	return c
}

func count(c *collector) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.recs)
}

// none fails if any collector gets a record at any look over d.
func none(t *testing.T, d time.Duration, what string, cs ...*collector) {
	t.Helper()
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(globEvery / 2) {
		for _, c := range cs {
			if n := count(c); n != 0 {
				t.Fatalf("%s: %d records read", what, n)
			}
		}
	}
}

// A's file appears while both still wait for their first: either could
// have written it, so neither reads it on its times, however long the
// agent's own word takes (far past any hold). Once A's agent names it
// (omp's terminal record), A reads it and B never does.
func TestExclusiveRivalsFileWaitsForEvidence(t *testing.T) {
	envA, envB, h := neighbours(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	aGlob := watch(ctx, folderSpec(h), envA)
	b := watch(ctx, folderSpec(h), envB)
	time.Sleep(3 * globEvery)
	writeLine(t, filepath.Join(h, "a.jsonl"), `{"f":"a1"}`)
	none(t, 100*globEvery, "before any evidence", aGlob, b)
	a := watch(ctx, namedSpec(filepath.Join(h, "a.jsonl")), envA)
	a.wait(t, 1)
	writeLine(t, filepath.Join(h, "a.jsonl"), `{"f":"a2"}`)
	a.wait(t, 2)
	none(t, 50*globEvery, "B after A named its file", b)
}

// A session that ended with no file of its own leaves the files it could
// have written out of its neighbour's reach; a file born after it ended
// is free.
func TestExclusiveEndedRivalsFileStaysOut(t *testing.T) {
	envA, envB, h := neighbours(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctxA, endA := context.WithCancel(ctx)
	watch(ctxA, folderSpec(h), envA)
	b := watch(ctx, folderSpec(h), envB)
	time.Sleep(3 * globEvery)
	writeLine(t, filepath.Join(h, "a.jsonl"), `{"f":"a1"}`)
	time.Sleep(5 * globEvery)
	endA()
	none(t, 50*globEvery, "B after A ended", b)
	time.Sleep(time.Second) // the next file is born a whole second later
	writeLine(t, filepath.Join(h, "b.jsonl"), `{"f":"b1"}`)
	if got := b.wait(t, 1); got[0] != `{"f":"b1"}` {
		t.Fatalf("B read %v", got)
	}
	time.Sleep(10 * globEvery)
	if n := count(b); n != 1 {
		t.Fatalf("B read %d records, want only its own", n)
	}
}

// The file a session's command line names (the helper starts Pi with
// --session) is its own from the start: the session takes it at once,
// and the other, which the times alone would favour, never.
func TestExclusiveSessionArgumentIsEvidence(t *testing.T) {
	envA, envB, h := neighbours(t)
	file := filepath.Join(h, "a.jsonl")
	envA.Vars[VarPaneCommand] = `pi --session "` + file + `"`
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := watch(ctx, folderSpec(h), envA)
	b := watch(ctx, folderSpec(h), envB)
	time.Sleep(3 * globEvery)
	writeLine(t, file, `{"f":"a1"}`)
	a.wait(t, 1)
	none(t, 50*globEvery, "B", b)
}

// Two sessions each started on a file of their own; only A writes, then A
// closes. B knows its own file and guesses none: A's stays unread.
func TestExclusiveLaunchedSessionGuessesNoFile(t *testing.T) {
	envA, envB, h := neighbours(t)
	fileA, fileB := filepath.Join(h, "a.jsonl"), filepath.Join(h, "b.jsonl")
	envA.Vars[VarPaneCommand] = "pi --session " + fileA
	envB.Vars[VarPaneCommand] = "pi --session " + fileB
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctxA, endA := context.WithCancel(ctx)
	a := watch(ctxA, folderSpec(h), envA)
	b := watch(ctx, folderSpec(h), envB)
	time.Sleep(3 * globEvery)
	writeLine(t, fileA, `{"f":"a1"}`)
	a.wait(t, 1)
	endA()
	writeLine(t, fileA, `{"f":"a2"}`)
	none(t, 50*globEvery, "B after A closed", b)
	writeLine(t, fileB, `{"f":"b1"}`)
	if got := b.wait(t, 1); len(got) != 1 || got[0] != `{"f":"b1"}` {
		t.Fatalf("B read %v", got)
	}
}

// A was started on X, moved to Y with /new (followed on evidence), and the
// helper restarted: A goes back to Y and does not keep X. Once A closed,
// B resuming X takes it.
func TestExclusiveLaunchFileFreeAfterNew(t *testing.T) {
	envA, envB, h := neighbours(t)
	x, y := filepath.Join(h, "x.jsonl"), filepath.Join(h, "y.jsonl")
	writeLine(t, x, `{"f":"x1"}`)
	writeLine(t, y, `{"f":"y1"}`)
	envA.Vars[VarPaneCommand] = "pi --session " + x
	saveFollow(envA, y, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctxA, endA := context.WithCancel(ctx)
	a := watch(ctxA, folderSpec(h), envA)
	if got := a.wait(t, 1); got[0] != `{"f":"y1"}` {
		t.Fatalf("A read %v", got)
	}
	claims.Lock()
	owner := claims.owner[x]
	claims.Unlock()
	if owner == envA.SessionID {
		t.Fatal("A keeps the file it left")
	}
	endA()
	time.Sleep(5 * globEvery)
	envB.Vars[VarPaneCommand] = "pi --session " + x
	b := watch(ctx, folderSpec(h), envB)
	if got := b.wait(t, 1); got[0] != `{"f":"x1"}` {
		t.Fatalf("B read %v", got)
	}
}

// A file followed by a guess before a restart gives way to the file the
// command line names.
func TestExclusiveNamedFileWinsOverGuess(t *testing.T) {
	env, _, h := neighbours(t)
	x, y := filepath.Join(h, "x.jsonl"), filepath.Join(h, "y.jsonl")
	writeLine(t, x, `{"f":"x1"}`)
	writeLine(t, y, `{"f":"y1"}`)
	env.Vars[VarPaneCommand] = "pi --session " + x
	saveFollow(env, y, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := watch(ctx, folderSpec(h), env)
	if got := a.wait(t, 1); got[0] != `{"f":"x1"}` {
		t.Fatalf("read %v", got)
	}
	time.Sleep(10 * globEvery)
	if n := count(a); n != 1 {
		t.Fatalf("read %d records, want only x", n)
	}
}

// A watcher cancelled before it had a file lets go of the file its
// command line named.
func TestExclusiveReservationReleased(t *testing.T) {
	env, _, h := neighbours(t)
	x := filepath.Join(h, "x.jsonl")
	env.Vars[VarPaneCommand] = "pi --session " + x
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = File{kind: "jsonl"}.Watch(ctx, folderSpec(h), env, func(harness.Record) {})
		close(done)
	}()
	time.Sleep(3 * globEvery)
	cancel()
	<-done
	claims.Lock()
	_, held := claims.owner[x]
	claims.Unlock()
	if held {
		t.Fatal("the named file stays claimed")
	}
}

func TestArgFile(t *testing.T) {
	for cmd, want := range map[string]string{
		`pi --session /a/b.jsonl`:         "/a/b.jsonl",
		`pi --session=/a/./b.jsonl --x`:   "/a/b.jsonl",
		`pi --session "/a b/c.jsonl"`:     "/a b/c.jsonl",
		`pi --session private-pi`:         "",
		`pi --model x`:                    "",
		`pi --session`:                    "",
		`omp --resume /a/b.jsonl`:         "",
		`"pi" "--session" "/x/y z.jsonl"`: "/x/y z.jsonl",
	} {
		if got := argFile(harness.Env{Vars: map[string]string{VarPaneCommand: cmd}}); got != want {
			t.Errorf("argFile(%q) = %q, want %q", cmd, got, want)
		}
	}
}
