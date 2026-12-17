package engine

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/session"
)

// A restore starts the id again with a higher count of starts. The engine
// serves the later start, whichever of the removal of the earlier one and
// the later start's session event its goroutines run first; late word of
// the earlier start, a session event or its removal, changes nothing.
func TestALaterStartOfAnIDOutlivesTheEarlierOnesRemoval(t *testing.T) {
	const id = "s_forgetrun1"
	e, _ := newFake(t, id, "1.2.3")
	info := session.Session{ID: id, Agent: "fake", Managed: true, Cwd: t.TempDir()}
	first := info
	first.Run = 1
	second := info
	second.Run = 2
	old := e.track(first)
	now := e.track(second) // the restore's event before the removal ran
	if now == old {
		t.Fatal("the later start is served by the earlier one's state")
	}
	e.forgetRun(id, 1) // the removal of the earlier start, late
	if again := e.track(first); again != now {
		t.Fatal("late word of the earlier start replaced the later one")
	}
	e.mu.Lock()
	kept := e.sessions[id]
	e.mu.Unlock()
	if kept != now {
		t.Fatal("the removal of the earlier start dropped the later one")
	}
	e.forgetRun(id, 2)
	e.mu.Lock()
	_, still := e.sessions[id]
	e.mu.Unlock()
	if still {
		t.Fatal("the removal of the start served left it served")
	}
}
