package source

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// neighbours are two sessions of one agent in one folder, both still
// without a file, A started before B, with another agent of the kind in
// the folder as each sees it and nobody holding a file open.
func neighbours(t *testing.T) (envA, envB harness.Env, home string) {
	envA, home = testEnv(t)
	envA.SessionID, envA.Agent = "s_doubtaaaa1", "omp"
	envA.Vars["created"] = time.Now().Add(-2 * time.Second).UTC().Format(time.RFC3339)
	envA.Procs = &fakeProcs{tree: []int{100}, others: map[string]bool{envA.Cwd: true}}
	envB = envA
	envB.Vars = map[string]string{VarHome: home, "created": time.Now().Add(-time.Second).UTC().Format(time.RFC3339)}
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

// A's file appears while both wait for their first. Its times fit B as
// well as A, so B does not read it; once A's agent names it (omp's
// terminal record), B never does.
func TestExclusiveDoubtfulFileWaitsForTheAgentsWord(t *testing.T) {
	envA, envB, h := neighbours(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	watch(ctx, exclusiveSpec(), envA)
	b := watch(ctx, exclusiveSpec(), envB)
	time.Sleep(30 * time.Millisecond)
	writeLine(t, filepath.Join(h, "a.jsonl"), `{"f":"a1"}`)
	time.Sleep(guessHold() * 2 / 3)
	a := watch(ctx, sspec("t", map[string]any{"glob": "~/a.jsonl", "follow": true, "exclusive": true}), envA)
	a.wait(t, 1)
	writeLine(t, filepath.Join(h, "a.jsonl"), `{"f":"a2"}`)
	a.wait(t, 2)
	time.Sleep(5 * guessHold())
	if n := count(b); n != 0 {
		t.Fatalf("B read %d records of A's file", n)
	}
}

// With no word from any agent, a guess is taken after the hold, as before;
// when the agent then names the file as another session's, the guesser
// lets go of it and reads nothing more of it.
func TestExclusiveGuessGivesWayToEvidence(t *testing.T) {
	envA, envB, h := neighbours(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := watch(ctx, exclusiveSpec(), envB)
	time.Sleep(30 * time.Millisecond)
	start := time.Now()
	writeLine(t, filepath.Join(h, "a.jsonl"), `{"f":"a1"}`)
	b.wait(t, 1)
	if waited := time.Since(start); waited < guessHold() {
		t.Fatalf("B guessed after %v, before the hold of %v", waited, guessHold())
	}
	a := watch(ctx, sspec("t", map[string]any{"glob": "~/a.jsonl", "follow": true, "exclusive": true}), envA)
	a.wait(t, 1)
	time.Sleep(5 * globEvery)
	writeLine(t, filepath.Join(h, "a.jsonl"), `{"f":"a2"}`)
	a.wait(t, 2)
	time.Sleep(5 * guessHold())
	if n := count(b); n != 1 {
		t.Fatalf("B read %d records, want only the one before A named its file", n)
	}
}

// The file a session's command line names (the helper starts Pi with
// --session) is its own from the start: an earlier session takes it at
// once, and the later one, which the times alone would favour, never.
func TestExclusiveSessionArgumentIsEvidence(t *testing.T) {
	envA, envB, h := neighbours(t)
	file := filepath.Join(h, "a.jsonl")
	envA.Vars[VarPaneCommand] = `pi --session "` + file + `"`
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := watch(ctx, exclusiveSpec(), envA)
	b := watch(ctx, exclusiveSpec(), envB)
	time.Sleep(30 * time.Millisecond)
	start := time.Now()
	writeLine(t, file, `{"f":"a1"}`)
	a.wait(t, 1)
	if waited := time.Since(start); waited >= guessHold() {
		t.Fatalf("A waited %v for the file its command names", waited)
	}
	time.Sleep(5 * guessHold())
	if n := count(b); n != 0 {
		t.Fatalf("B read %d records of A's file", n)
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
