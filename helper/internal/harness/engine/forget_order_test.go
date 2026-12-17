package engine

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
)

// The earlier start's removal stops its session and then clears what it
// kept by id. A later start of the id that arrives meanwhile waits until
// that is done before it is installed, so nothing of it is cleared: its
// installation and the clean-up never overlap, whatever stop does.
func TestALaterStartWaitsForTheEarlierOnesCleanUp(t *testing.T) {
	const id = "s_forgetrun2"
	e, _ := newFake(t, id, "1.2.3")
	info := session.Session{ID: id, Agent: "fake", Managed: true, Cwd: t.TempDir()}
	first, second := info, info
	first.Run, second.Run = 1, 2
	old := e.track(first)
	old.mu.Lock() // stop blocks on it
	forgot := make(chan struct{})
	go func() { e.forgetRun(id, 1); close(forgot) }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		e.mu.Lock()
		_, still := e.sessions[id]
		e.mu.Unlock()
		if !still || time.Now().After(deadline) {
			break
		}
	}
	installed := make(chan *sess, 1)
	go func() { installed <- e.track(second) }()
	select {
	case <-installed:
		old.mu.Unlock()
		t.Fatal("the later start was installed while the earlier one's clean-up ran")
	case <-time.After(100 * time.Millisecond):
	}
	old.mu.Unlock()
	<-forgot
	now := <-installed
	e.mu.Lock()
	kept := e.sessions[id]
	e.mu.Unlock()
	if kept != now || now.info.Run != 2 {
		t.Fatal("the later start is not the one served")
	}
}
