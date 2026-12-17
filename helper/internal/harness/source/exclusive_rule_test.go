package source

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

func TestRule(t *testing.T) {
	alone := sessionFacts{Alone: true}
	launched := sessionFacts{Launched: true, Alone: true}
	for _, c := range []struct {
		name string
		s    sessionFacts
		f    fileFacts
		want ruling
	}{
		{"held by another process", launched, fileFacts{Held: Foreign, Launch: true}, unread},
		{"held by its own process", sessionFacts{}, fileFacts{Held: Mine, Others: true}, evidence},
		{"its launch path", sessionFacts{Launched: true}, fileFacts{Launch: true}, evidence},
		{"the launch path after another proven file", alone, fileFacts{Launch: true}, unread},
		{"a /new written while launched", launched, fileFacts{Written: true}, excluded},
		{"a remembered guess while launched", launched, fileFacts{Record: pathOnly, BornLate: true}, unread},
		{"a proven record", sessionFacts{}, fileFacts{Record: proven}, evidence},
		{"a write with a neighbour", sessionFacts{}, fileFacts{Written: true}, unread},
		{"a write to another session's file", alone, fileFacts{Written: true, Others: true}, unread},
		{"a write while alone", alone, fileFacts{Written: true}, excluded},
		{"a write while its process holds its file", sessionFacts{Alone: true, HeldTail: true}, fileFacts{Written: true}, unread},
		{"a file that lies there", alone, fileFacts{BornLate: true}, unread},
		{"a path-only record while alone", alone, fileFacts{Record: pathOnly, BornLate: true}, tentative},
		{"a path-only record of an older file", alone, fileFacts{Record: pathOnly}, unread},
		{"a path-only record with a neighbour", sessionFacts{}, fileFacts{Record: pathOnly, BornLate: true}, unread},
		{"a path-only record another names", alone, fileFacts{Record: pathOnly, BornLate: true, Others: true}, unread},
		{"a file of the first look", alone, fileFacts{First: true, BornLate: true}, tentative},
		{"an appending file of the first look", alone, fileFacts{First: true, SinceStart: true}, tentative},
		{"an old file of the first look", alone, fileFacts{First: true}, unread},
		{"a file of the first look while launched", launched, fileFacts{First: true, BornLate: true}, unread},
		{"a file of the first look another follows", alone, fileFacts{First: true, BornLate: true, Others: true}, unread},
		{"a file of the first look with a neighbour", sessionFacts{}, fileFacts{First: true, BornLate: true}, unread},
	} {
		if got := rule(c.s, c.f); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// folderSpec is the exclusive glob of one test's own folder, so sessions
// of other tests never count as neighbours.
func folderSpec(h string) harness.SourceSpec {
	return sspec("t", map[string]any{"glob": filepath.Join(h, "*.jsonl"), "follow": true, "exclusive": true})
}

func namedSpec(path string) harness.SourceSpec {
	return sspec("t", map[string]any{"glob": path, "follow": true, "exclusive": true})
}

func (f *fakeProcs) setOthers(cwd string, v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.others[cwd] = v
}

// neighbours are two sessions of one agent in one folder, A started
// before B, each seeing another agent of the kind in the folder and nobody
// holding a file open.
func neighbours(t *testing.T) (envA, envB harness.Env, home string) {
	envA, home = testEnv(t)
	envA.SessionID, envA.Agent = "s_ruleaaaaa1", "pi"
	envA.Vars["created"] = time.Now().Add(-2 * time.Second).UTC().Format(time.RFC3339)
	envA.Vars[VarTogoHome] = filepath.Join(home, ".togo")
	envA.Procs = &fakeProcs{tree: []int{100}, others: map[string]bool{envA.Cwd: true}}
	envB = envA
	envB.Vars = map[string]string{VarHome: home, VarTogoHome: filepath.Join(home, ".togo"),
		"created": time.Now().Add(-time.Second).UTC().Format(time.RFC3339)}
	envB.SessionID = "s_rulebbbbb1"
	envB.Procs = &fakeProcs{tree: []int{200}, others: map[string]bool{envA.Cwd: true}}
	return envA, envB, home
}

// lone is a session alone in its folder.
func lone(t *testing.T) (harness.Env, string) {
	env, _, h := neighbours(t)
	env.Procs.(*fakeProcs).setOthers(env.Cwd, false)
	return env, h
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

// none fails if any collector holds a record at any look over d.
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

// stays fails if c ever holds other than n records over d.
func stays(t *testing.T, c *collector, n int, d time.Duration, what string) {
	t.Helper()
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(globEvery / 2) {
		if got := count(c); got != n {
			t.Fatalf("%s: %d records, want %d", what, got, n)
		}
	}
}

func writeRecord(t *testing.T, env harness.Env, body string) {
	t.Helper()
	p := followFile(env)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A's file appears while both sessions look at the folder: either could
// have written it, so neither reads it, however long the agent's own word
// takes. Once A's agent names it (omp's terminal record), A reads it and B
// never does.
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

// A session alone in its folder reads the first file written there, and a
// file older than the session only once it is written again.
func TestExclusiveLoneSessionReadsWhatItWrites(t *testing.T) {
	env, h := lone(t)
	old := filepath.Join(h, "old.jsonl")
	writeLine(t, old, `{"f":"old1"}`)
	env.Vars["created"] = time.Now().Add(time.Minute).UTC().Format(time.RFC3339)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := watch(ctx, folderSpec(h), env)
	none(t, 10*globEvery, "a file that lies there", c)
	writeLine(t, old, `{"f":"old2"}`)
	if got := c.wait(t, 2); got[1] != `{"f":"old2"}` {
		t.Fatalf("read %v", got)
	}
	if _, rec := followed(env); rec != proven {
		t.Fatalf("record %v, want proven", rec)
	}
}

// (a) Two sessions launched on files of their own read them; A closes and
// B is alone, nobody writes. A's file stays A's.
func TestExclusiveClosedNeighboursFileStaysOut(t *testing.T) {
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
	writeLine(t, fileB, `{"f":"b1"}`)
	a.wait(t, 1)
	b.wait(t, 1)
	endA()
	envB.Procs.(*fakeProcs).setOthers(envB.Cwd, false)
	stays(t, b, 1, 50*globEvery, "B after A closed")
	writeLine(t, fileB, `{"f":"b2"}`)
	b.wait(t, 2)
	stays(t, b, 2, 20*globEvery, "B reading its own")
}

// (b) After a helper restart B looks first; A's unheld file is written
// while another agent of the kind works in the folder, A's watch not back
// yet. B reads none of it.
func TestExclusiveRestartedSessionWaitsForItsNeighbour(t *testing.T) {
	_, envB, h := neighbours(t)
	fileA := filepath.Join(h, "a.jsonl")
	writeLine(t, fileA, `{"f":"a1"}`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := watch(ctx, folderSpec(h), envB)
	time.Sleep(3 * globEvery)
	writeLine(t, fileA, `{"f":"a2"}`)
	writeLine(t, filepath.Join(h, "a-new.jsonl"), `{"f":"n1"}`)
	none(t, 50*globEvery, "B", b)
}

// (c) The launch path does not exist yet and a remembered guess does: the
// guess is not read, the launch path is once it is written.
func TestExclusiveLaunchPathRulesOutARememberedGuess(t *testing.T) {
	env, h := lone(t)
	x, y := filepath.Join(h, "x.jsonl"), filepath.Join(h, "y.jsonl")
	writeLine(t, y, `{"f":"y1"}`)
	env.Vars[VarPaneCommand] = "pi --session " + x
	writeRecord(t, env, `{"path":"`+y+`"}`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := watch(ctx, folderSpec(h), env)
	none(t, 20*globEvery, "the remembered guess", c)
	writeLine(t, x, `{"f":"x1"}`)
	if got := c.wait(t, 1); got[0] != `{"f":"x1"}` {
		t.Fatalf("read %v", got)
	}
	stays(t, c, 1, 10*globEvery, "only the launch path")
}

// (d) An earlier helper's record holds only a path: it is read while the
// session is alone, proven by the next write, and let go when evidence
// gives the file to another session.
func TestExclusivePathOnlyRecord(t *testing.T) {
	env, h := lone(t)
	y := filepath.Join(h, "y.jsonl")
	writeLine(t, y, `{"f":"y1"}`)
	writeRecord(t, env, `{"path":"`+y+`"}`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := watch(ctx, folderSpec(h), env)
	c.wait(t, 1)
	if _, rec := followed(env); rec != pathOnly {
		t.Fatalf("record %v before a write, want path only", rec)
	}
	writeLine(t, y, `{"f":"y2"}`)
	c.wait(t, 2)
	for end := time.Now().Add(time.Second); ; time.Sleep(globEvery) {
		if _, rec := followed(env); rec == proven {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the next write while alone did not prove the record")
		}
	}
	if !claimSure("s_ruleother1", y) {
		t.Fatal("evidence for another session refused")
	}
	time.Sleep(5 * globEvery)
	writeLine(t, y, `{"f":"y3"}`)
	stays(t, c, 2, 10*globEvery, "after evidence for another session")
}

// (d) With a neighbour present a path-only record waits for evidence.
func TestExclusivePathOnlyRecordWithANeighbour(t *testing.T) {
	_, env, h := neighbours(t)
	y := filepath.Join(h, "y.jsonl")
	writeLine(t, y, `{"f":"y1"}`)
	writeRecord(t, env, `{"path":"`+y+`"}`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := watch(ctx, folderSpec(h), env)
	none(t, 20*globEvery, "a path-only record with a neighbour", c)
}

// The file a session's command line names (the helper starts Pi with
// --session) is its own from the start, and the other session's never.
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

// A was launched on X, moved to Y with a proven /new, and the helper
// restarted: A goes back to Y and keeps nothing of X. Once A closed, B
// resuming X takes it.
func TestExclusiveLaunchFileFreeAfterNew(t *testing.T) {
	envA, envB, h := neighbours(t)
	x, y := filepath.Join(h, "x.jsonl"), filepath.Join(h, "y.jsonl")
	writeLine(t, x, `{"f":"x1"}`)
	writeLine(t, y, `{"f":"y1"}`)
	envA.Vars[VarPaneCommand] = "pi --session " + x
	saveFollow(envA, y)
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

// A watch cancelled before it had a file lets go of the file its command
// line named.
func TestExclusiveReservationReleased(t *testing.T) {
	env, h := lone(t)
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

func TestOthersRecords(t *testing.T) {
	env, _ := lone(t)
	other := env
	other.SessionID = "s_ruleother2"
	saveFollow(other, "/a/b.jsonl")
	saveFollow(env, "/a/mine.jsonl")
	got := othersRecords(env)
	if !got["/a/b.jsonl"] || got["/a/mine.jsonl"] || len(got) != 1 {
		t.Fatalf("others' records = %v", got)
	}
	if !strings.HasSuffix(followFile(env), env.SessionID+".json") {
		t.Fatal(followFile(env))
	}
}

// An agent worked at the desk before anything watched its session; the app
// opens it later. Alone in its folder, its conversation is read at the
// first look and proven by its next write: Kimi, and Pi resumed with
// --continue, which names no file.
func TestExclusiveDeskConversationReadAtFirstLook(t *testing.T) {
	for _, tc := range []struct{ agent, command string }{{"kimi", "kimi"}, {"pi", "pi --continue"}} {
		t.Run(tc.agent, func(t *testing.T) {
			env, h := lone(t)
			env.Agent = tc.agent
			env.Vars[VarPaneCommand] = tc.command
			f := filepath.Join(h, "desk.jsonl")
			writeLine(t, f, `{"f":"d1"}`)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c := watch(ctx, folderSpec(h), env)
			c.wait(t, 1)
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

// The same conversation with a live neighbour of the kind in the folder
// stays unread, also once the neighbour ends while the session waits.
func TestExclusiveDeskConversationWithANeighbour(t *testing.T) {
	env, _, h := neighbours(t)
	writeLine(t, filepath.Join(h, "desk.jsonl"), `{"f":"d1"}`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := watch(ctx, folderSpec(h), env)
	none(t, 20*globEvery, "with a live neighbour", c)
	env.Procs.(*fakeProcs).setOthers(env.Cwd, false)
	none(t, 30*globEvery, "after the neighbour ended", c)
}
