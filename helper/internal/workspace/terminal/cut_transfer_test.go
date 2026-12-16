package terminal

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// What the record had online in a session is a fact of this process's
// start. A conversation another session took up since is that session's:
// the one it left gets a loading row of its own when it is relaunched,
// before the engine serves it, as if nothing had been recorded.
func TestATakenConversationIsNoLongerTheOldSessions(t *testing.T) {
	for _, restart := range []bool{false, true} {
		name := map[bool]string{false: "fresh", true: "restart"}[restart]
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if restart {
				r := newRig(t, dir, Options{})
				r.session("s1", "codex", "/w", 4)
				publishCodex(r, "s1", "n", 0)
				r.close()
			}
			listing, resume := make(chan struct{}), make(chan struct{})
			var once sync.Once
			r := newRig(t, dir, Options{Tick: 30 * time.Millisecond, Pending: func(string) ([]wire.Approval, bool) { return nil, true },
				Sessions: func(context.Context) ([]string, error) {
					once.Do(func() { close(listing) })
					<-resume
					return []string{"s1"}, nil
				}})
			defer r.close()
			r.session("s1", "codex", "/w", 4)
			<-listing
			// Shown during the first listing: no flush while it waits.
			r.term.Published(engine.Published{Session: "s1", Adapter: "codex", Conversation: "n", Named: true,
				Mapped: true, Status: &harness.StatusBlock{Model: "m"}})
			close(resume)
			r.flush()
			n := r.shown("s1")
			if n != ConversationID(host, "s1", "n") {
				t.Fatalf("s1 shows %q", n)
			}
			r.term.SessionChanged(session.Session{ID: "s1", Agent: "codex", Cwd: "/w", Status: "ended", Managed: true})
			r.flush()
			r.session("s2", "codex", "/w", 5)
			publishCodex(r, "s2", "n", 0)
			if r.shown("s2") != n || r.shown("s1") != "" {
				t.Fatal("s2 did not take up n")
			}
			r.session("s1", "codex", "/w", 6)
			r.term.SessionChanged(session.Session{ID: "s1", Agent: "codex", Cwd: "/w", Status: "running", Managed: true})
			for deadline := time.Now().Add(5 * time.Second); r.shown("s1") == ""; time.Sleep(10 * time.Millisecond) {
				if r.flush(); time.Now().After(deadline) {
					t.Fatal("the relaunched session shows nothing until its engine is served")
				}
			}
			if r.shown("s1") == n || r.shown("s2") != n {
				t.Fatalf("s1 shows %q, s2 %q", r.shown("s1"), r.shown("s2"))
			}
		})
	}
}

// openFails cannot read back the requests open in the record while down.
type openFails struct {
	*store.Store
	mu   sync.Mutex
	down bool
}

func (f *openFails) OpenRequests(ctx context.Context, session string) ([]store.OpenRequest, error) {
	f.mu.Lock()
	down := f.down
	f.mu.Unlock()
	if down {
		return nil, errors.New("the store cannot be read")
	}
	return f.Store.OpenRequests(ctx, session)
}

// A move away from the record still owed when another session takes up
// a conversation the record had online in the first: finished later, it
// leaves the conversation where the other session shows it, online.
func TestAnOwedLeaveSparesWhatAnotherSessionShows(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, dir, Options{})
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "n", 0)
	n, err := r.st.ConversationByNative(t.Context(), "codex", "n", "s1")
	if err != nil {
		t.Fatal(err)
	}
	r.close()
	r = newRig(t, dir, Options{Retry: 10 * time.Millisecond, Pending: func(string) ([]wire.Approval, bool) { return nil, true },
		Sessions: func(context.Context) ([]string, error) { return []string{"s1"}, nil }})
	defer r.close()
	f := &openFails{Store: r.st, down: true}
	r.term.Attach(f)
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "m", 0) // the chat moved on; leaving n is owed
	r.term.SessionChanged(session.Session{ID: "s1", Agent: "codex", Cwd: "/w", Status: "ended", Managed: true})
	r.flush()
	r.session("s2", "codex", "/w", 5)
	publishCodex(r, "s2", "n", 0)
	if r.shown("s2") != n {
		t.Fatalf("s2 shows %q, want %q", r.shown("s2"), n)
	}
	r.session("s1", "codex", "/w", 6)
	r.term.SessionChanged(session.Session{ID: "s1", Agent: "codex", Cwd: "/w", Status: "running", Managed: true})
	f.mu.Lock()
	f.down = false
	f.mu.Unlock()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		r.flush()
		ch := make(chan bool, 1)
		if err := r.term.ask(t.Context(), func() { ch <- r.term.sessions["s1"].left }); err != nil {
			t.Fatal(err)
		}
		if <-ch {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the owed leave never ran")
		}
	}
	r.flush()
	if c := read(t, r.st).convs[n]; c == nil || c.Availability != "online" || c.SessionID != "s2" {
		t.Fatalf("n after s1's owed leave: %+v", c)
	}
}
