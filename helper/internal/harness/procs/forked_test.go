package procs

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// A program being started is, until it runs, a copy of this process with
// every file this process has open. It writes none of them: a file only the
// helper has open is held by nobody while the helper starts programs.
func TestHoldersLeavesOutProgramsBeingStarted(t *testing.T) {
	bin, err := exec.LookPath("true")
	if err != nil {
		t.Skip("true unavailable")
	}
	p := filepath.Join(t.TempDir(), "open.jsonl")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				_ = exec.Command(bin).Run()
			}
		}()
	}
	looks, wrong := 0, 0
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); looks++ {
		held, err := Holders(context.Background(), []string{p})
		if err != nil {
			t.Fatal(err)
		}
		if len(held) != 0 {
			wrong++
		}
	}
	if wrong > 0 {
		t.Fatalf("%d of %d looks found another holder", wrong, looks)
	}
}

func TestStartingIsOnlyACopyOfThisProcess(t *testing.T) {
	me, name := os.Getpid(), filepath.Base(os.Args[0])
	for _, c := range []struct {
		parent  int
		command string
		want    bool
	}{
		{me, name, true},
		{me, name[:4], true},
		{me, "node", false},
		{me, "", false},
		{me + 1, name, false},
	} {
		if got := starting(c.parent, c.command); got != c.want {
			t.Errorf("starting(%d, %q) = %v", c.parent, c.command, got)
		}
	}
	if p, c := parseStat("42 (a (b) c) S 7 42 42"); p != 7 || c != "a (b) c" {
		t.Errorf("parseStat: %d %q", p, c)
	}
}

// Only what a program being started got from this process is left out: a
// process of another parent that held the file holds it for this look, also
// when it closed it since.
func TestInheritedIsOnlyOfAChild(t *testing.T) {
	me, name := os.Getpid(), filepath.Base(os.Args[0])
	for _, c := range []struct {
		parent  int
		command string
		open    bool
		want    bool
	}{
		{me + 1, "node", false, false},
		{me + 1, "node", true, false},
		{0, "", false, false}, // gone: nothing says it was a child
		{me, name, true, true},
		{me, "true", false, true}, // it runs its own program now
		{me, "node", true, false},
	} {
		if got := inherited(c.parent, c.command, func() bool { return c.open }); got != c.want {
			t.Errorf("inherited(%d, %q, open %v) = %v", c.parent, c.command, c.open, got)
		}
	}
}
