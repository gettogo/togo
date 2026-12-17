package engine

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
)

func twoStarts(t *testing.T, id string) (*Engine, session.Session, session.Session) {
	t.Helper()
	e, _ := newFake(t, id, "1.2.3")
	info := session.Session{ID: id, Agent: "fake", Managed: true, Cwd: t.TempDir()}
	first, second := info, info
	first.Run, second.Run = 1, 2
	return e, first, second
}

// A restore begins start 2: the engine lets go of start 1 then, and
// serves start 2 from its event on. Late word of start 1, a session event
// or its end, changes nothing; the end of start 2 lets go of it.
func TestALaterStartOfAnIDOutlivesTheEarlierOnesEnd(t *testing.T) {
	const id = "s_forgetrun1"
	e, first, second := twoStarts(t, id)
	old := e.track(first)
	e.starts.Begin(id, 2)
	now := e.track(second)
	if now == old {
		t.Fatal("the later start is served by the earlier one's state")
	}
	e.starts.End(id, 1)
	if again := e.track(first); again != now {
		t.Fatal("late word of the earlier start replaced the later one")
	}
	e.starts.End(id, 2)
	e.mu.Lock()
	_, still := e.sessions[id]
	e.mu.Unlock()
	if still {
		t.Fatal("the end of the start served left it served")
	}
}

// The end of start 1 stops its session and clears what it kept by id. A
// later start that arrives meanwhile is installed only once that is done,
// whatever stop does.
func TestALaterStartWaitsForTheEarlierOnesCleanUp(t *testing.T) {
	const id = "s_forgetrun2"
	e, first, second := twoStarts(t, id)
	old := e.track(first)
	old.mu.Lock() // stop blocks on it
	begun := make(chan struct{})
	go func() { e.starts.Begin(id, 2); close(begun) }()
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
	<-begun
	now := <-installed
	e.mu.Lock()
	kept := e.sessions[id]
	e.mu.Unlock()
	if kept != now || now.info.Run != 2 {
		t.Fatal("the later start is not the one served")
	}
}

// A restore prepares start 2's endpoint before tmux starts; word of start
// 1's end comes after that. Start 2 keeps its endpoint and server.
func TestTheEndOfStartOneLeavesStartTwosEndpoint(t *testing.T) {
	const id = "s_endpoint2a"
	e := fakeServerEngine(t, "serve")
	t.Cleanup(func() { e.Forget(id) })
	e.track(session.Session{ID: id, Agent: "fakesrv", Managed: true, Cwd: e.cfg.TogoHome, Run: 1})
	e.starts.Begin(id, 2)
	if args := e.EndpointArgs("fakesrv", id, e.cfg.TogoHome); len(args) == 0 {
		t.Fatal("start 2 got no endpoint")
	}
	e.starts.End(id, 1)
	e.eps.mu.Lock()
	_, kept := e.eps.byID[id]
	e.eps.mu.Unlock()
	e.srv.mu.Lock()
	_, serving := e.srv.byID[id]
	e.srv.mu.Unlock()
	if !kept || !serving {
		t.Fatalf("the end of start 1 retired start 2's endpoint (endpoint %v, server %v)", kept, serving)
	}
}
