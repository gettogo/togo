package dispatch

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// Text queued by an earlier helper, which named the agent's process by its
// start alone, is still this process's queue once the helper names it by
// its birth: the owner it was queued under is the one found.
func TestQueuedTextKeepsItsOwnerOverAnUpdate(t *testing.T) {
	at := time.Unix(1_700_000_000, 123_000_000)
	before := Binding{terminal.Binding{SessionID: "s1", ConversationID: "c1", Generation: "g1", Native: "n",
		Incarnation: terminal.Incarnation{PID: 42, Started: at}}}
	after := before
	after.Incarnation.Birth = "boot:4321"
	for _, named := range []bool{true, false} {
		if a, b := before.owner("tok", named), after.owner("tok", named); a != b {
			t.Fatalf("named %v: queued under %s, looked for under %s", named, a, b)
		}
	}
}

// A send an earlier helper kept a proof of has no birth in it. Once the
// live binding is found to be its process, the agent's record is read for
// that process by its birth, so setting the clock does not make it look
// gone, and the mark keeps the start the proof was made with.
func TestAnOldProofReadsForTheBirthOfItsProcess(t *testing.T) {
	at := time.Unix(1_700_000_000, 123_000_000)
	r := reader{PID: 42, Started: at}
	b := Binding{terminal.Binding{LaunchFile: "/f", Incarnation: terminal.Incarnation{PID: 42, Started: at, Birth: "boot:4321"}}}
	if !b.Incarnation.Same(r.process()) {
		t.Fatal("the proof's process is not the binding's")
	}
	p := r.promptProcess(b)
	if p.Birth != "boot:4321" || !p.Started.Equal(at) || p.PID != 42 || p.LaunchFile != "/f" {
		t.Fatalf("the process read for: %+v", p)
	}
	if kept := (reader{PID: 42, Started: at, Birth: "boot:1"}).promptProcess(b); kept.Birth != "boot:1" {
		t.Fatalf("a proof's own birth was replaced: %+v", kept)
	}
}
