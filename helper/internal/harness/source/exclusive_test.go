package source

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Two Pi sessions in one folder with no process view: A writes its first
// file while it is alone there and reads it. B starts and writes its own:
// with A looking at the folder neither is alone, so A never joins B's
// file and B, with no evidence, reads nothing.
func TestExclusiveGlobKeepsNeighboursApart(t *testing.T) {
	envA, h := testEnv(t)
	envA.SessionID = "s_exclaaaa01"
	envA.Vars["created"] = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	envB := envA
	envB.Vars = map[string]string{}
	for k, v := range envA.Vars {
		envB.Vars[k] = v
	}
	envB.SessionID = "s_exclbbbb01"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	spec := folderSpec(h)
	a := watch(ctx, spec, envA)
	time.Sleep(5 * globEvery)
	_ = os.WriteFile(filepath.Join(h, "a.jsonl"), []byte(`{"f":"a1"}`+"\n"), 0o600)
	if got := a.wait(t, 1); got[0] != `{"f":"a1"}` {
		t.Fatalf("A first = %v", got)
	}
	envB.Vars["created"] = time.Now().UTC().Format(time.RFC3339)
	b := watch(ctx, spec, envB)
	time.Sleep(5 * globEvery)
	_ = os.WriteFile(filepath.Join(h, "b.jsonl"), []byte(`{"f":"b1"}`+"\n"), 0o600)
	none(t, 20*globEvery, "B without evidence", b)
	if n := count(a); n != 1 {
		t.Fatalf("A read %d records, want only its own", n)
	}
}

// A folder counts a session once per way it looks at it: a feed restarted
// on another watch, and a named file beside the glob, leave it present
// until both are gone.
func TestPresenceCountsEveryLook(t *testing.T) {
	dir, id := "/x/presence", "s_presence01"
	arrive(dir, id)
	arrive(dir, id)
	leave(dir, id)
	if !othersLook(dir, "s_other00001") {
		t.Fatal("the session left with one look still open")
	}
	leave(dir, id)
	if othersLook(dir, "s_other00001") {
		t.Fatal("the session stays after both looks ended")
	}
}

// A claim on evidence takes a file from a session that followed it
// without, never from one that followed it on evidence.
func TestClaimsOnEvidence(t *testing.T) {
	p := "/x/claims-evidence/a.jsonl"
	if !claimOwn("s_one0000001", p) || claimOwn("s_two0000001", p) {
		t.Fatal("a file followed by exclusion was shared")
	}
	if !claimSure("s_two0000001", p) || !lostTo("s_one0000001", p) {
		t.Fatal("evidence did not take the file")
	}
	if claimSure("s_one0000001", p) {
		t.Fatal("evidence was taken by other evidence")
	}
	if !othersFile("s_two0000001", p) {
		t.Fatal("the session that followed the file before is forgotten")
	}
	releaseClaim("s_two0000001", p)
}
