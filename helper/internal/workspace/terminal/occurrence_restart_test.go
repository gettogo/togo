package terminal

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// Kill only the test subprocess, with the first occurrence committed.
// The second helper sees either the desk resolution (no further server
// request at all) or a fresh live call with exactly the same ID and time.
func TestCodexOccurrenceAcrossHelperDeath(t *testing.T) {
	const child = "TOGO_TEST_CODEX_OCCURRENCE_CHILD"
	ask := func(marker string) harness.Item {
		it := question("q", "turn")
		it.Question.Occurrence = marker
		it.Question.Questions[0].Options = []harness.Choice{{ID: "yes", Label: "Yes"}}
		it.Question.Questions[0].AllowText = false
		return it
	}
	start := func(dir, marker string) *rig {
		l := &live{}
		waiting := engine.Waiting{Session: "s1", Conversation: "n", Named: true}
		if marker != "" {
			waiting.Requests = []engine.WaitingRequest{{ID: "q", Item: ask(marker)}}
		}
		l.set(true, waiting)
		r := newRig(t, dir, Options{Waiting: l.waiting, CloseGrace: time.Millisecond})
		r.session("s1", "codex", "/w", 4)
		if marker != "" {
			publishCodex(r, "s1", "n", 0, ask(marker))
		} else {
			publishCodex(r, "s1", "n", 0)
		}
		return r
	}
	if dir := os.Getenv(child); dir != "" {
		r := start(dir, "first")
		if len(openIn(read(t, r.st))) != 1 {
			t.Fatal("ask never opened")
		}
		syscall.Kill(os.Getpid(), syscall.SIGKILL)
		select {}
	}
	for _, marker := range []string{"", "second"} {
		dir := t.TempDir()
		cmd := exec.Command(os.Args[0], "-test.run=^TestCodexOccurrenceAcrossHelperDeath$", "-test.count=1")
		cmd.Env = append(os.Environ(), child+"="+dir)
		out, err := cmd.CombinedOutput()
		if cmd.ProcessState == nil || cmd.ProcessState.Sys() != syscall.WaitStatus(syscall.SIGKILL) {
			t.Fatalf("child %v: %s", err, out)
		}
		db := openStore(t, dir)
		before := read(t, db)
		old := before.requests[openIn(before)[0]]
		db.Close()
		r := start(dir, marker)
		defer r.close()
		if marker == "" {
			for until := time.Now().Add(4 * time.Second); len(openIn(read(t, r.st))) != 0; {
				if time.Now().After(until) {
					t.Fatal("desk resolution left an open question after restart")
				}
				time.Sleep(10 * time.Millisecond)
				publishCodex(r, "s1", "n", 0)
			}
			continue
		}
		now := read(t, r.st).requests[old.ID]
		if now == nil || now.State != "open" || now.Rev == old.Rev {
			t.Fatal("new request kept stale revision")
		}
		a := store.Answer{ConversationID: old.ConversationID, Generation: old.Generation, RunID: old.RunID, RequestID: old.ID, RequestRev: old.Rev, ChoiceID: "yes"}
		for range 2 {
			got, w, err := r.st.Admit(t.Context(), "phone", "k", a, store.Admission{})
			if err != nil || got.State != "refused" || got.Reason != "conflict" || got.CurrentRev != now.Rev || w.EffectID != "" {
				t.Fatalf("stale reply: %s/%s, %v", got.State, got.Reason, err)
			}
		}
	}
}
