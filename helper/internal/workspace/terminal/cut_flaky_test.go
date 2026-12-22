package terminal

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// onlineFails is a store whose list of online conversations cannot be
// read on its nth read, or on every read while down is set.
type onlineFails struct {
	*store.Store
	mu    sync.Mutex
	calls int
	nth   int
	down  bool
}

func (f *onlineFails) OnlineOf(ctx context.Context, session string) ([]store.Online, error) {
	f.mu.Lock()
	f.calls++
	fail := f.down || f.calls == f.nth
	f.mu.Unlock()
	if fail {
		return nil, errors.New("the store cannot be read")
	}
	return f.Store.OnlineOf(ctx, session)
}

func (f *onlineFails) isDown() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.down
}

func (f *onlineFails) up() {
	f.mu.Lock()
	f.down = false
	f.mu.Unlock()
}

type settled struct{ availability, history, reason string }

// cutAfterRestart records a complete conversation (unless the session has
// nothing recorded), starts a helper again over the same record with f as
// its store, and cuts the session off during the first listing. It
// returns the conversation and a function that reads how it stands.
func cutAfterRestart(t *testing.T, cut string, f *onlineFails) (string, func() settled) {
	dir := t.TempDir()
	opt := Options{Page: 2, Retry: 10 * time.Millisecond, Describe: describe("pi", false),
		Sessions: func(context.Context) ([]string, error) { return []string{"s1"}, nil },
		Pending:  func(string) ([]wire.Approval, bool) { return nil, true }}
	id := ""
	if cut != "placeholder" {
		// The first listing waits until the rig knows the session: listed
		// before that, it is recorded under no agent, and the conversation
		// is not found by the agent's name.
		known, first := make(chan struct{}), opt
		first.Sessions = func(context.Context) ([]string, error) {
			<-known
			return []string{"s1"}, nil
		}
		r := newRig(t, dir, first)
		r.session("s1", "pi", "/w", 10)
		close(known)
		p := loading("s1", old(3, 0)...)
		p.History = engine.HistoryComplete
		r.term.Published(p)
		r.flush()
		var err error
		if id, err = r.st.ConversationByNative(t.Context(), "pi", "n1", "s1"); err != nil {
			t.Fatal(err)
		}
		r.close()
	}
	listing, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	opt.Sessions = func(context.Context) ([]string, error) {
		once.Do(func() { close(listing) })
		<-resume
		return []string{"s1"}, nil
	}
	r := newRig(t, dir, opt)
	t.Cleanup(r.close)
	f.Store = r.st
	r.term.Attach(f)
	r.session("s1", "pi", "/w", 10)
	<-listing
	end := func() {
		r.term.SessionChanged(session.Session{ID: "s1", Name: "s1", Agent: "pi", Cwd: "/w", Status: "ended", Managed: true})
	}
	switch cut {
	case "ended":
		end()
	case "moved":
		m := loading("s1", old(1, 9)...)
		m.Conversation, m.History = "n2", engine.HistoryComplete
		r.term.Published(m)
	case "removed":
		r.term.SessionRemoved("s1", 0)
	}
	close(resume)
	if !f.isDown() {
		// While the record cannot be read nothing of the session is written.
		r.flush()
	}
	if cut == "placeholder" {
		// Nothing is shown for a session before what the record holds of it
		// is known: a store that cannot say comes back first.
		f.up()
		for deadline := time.Now().Add(5 * time.Second); id == ""; time.Sleep(10 * time.Millisecond) {
			if id = r.shown("s1"); id == "" && time.Now().After(deadline) {
				t.Fatal("no placeholder was shown")
			}
		}
		end()
		r.flush()
	}
	return id, func() settled {
		r.flush()
		c := read(t, r.st).convs[id]
		if c == nil {
			t.Fatal("no conversation")
		}
		return settled{c.Availability, c.History, c.HistoryReason}
	}
}

// The list of what a session had online is read in one place. Whichever
// read of it fails, once or until later, a session cut off after a
// restart ends as it would with no failure, and is never complete.
func TestACutEndsTheSameWhenTheRecordFailsToRead(t *testing.T) {
	for _, cut := range []string{"moved", "removed", "ended", "placeholder"} {
		_, now := cutAfterRestart(t, cut, &onlineFails{})
		want := now()
		if want.history == engine.HistoryComplete || want.history == engine.HistoryLoading {
			t.Fatalf("%s with no failure: %+v", cut, want)
		}
		for _, fail := range []string{"1", "2", "3", "down"} {
			t.Run(cut+"/"+fail, func(t *testing.T) {
				f := &onlineFails{down: fail == "down"}
				fmt.Sscan(fail, &f.nth)
				_, now := cutAfterRestart(t, cut, f)
				// While the list cannot be read, the record stays as the last
				// helper left it: nothing of it can be settled before it is known.
				f.up()
				var got settled
				for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
					if got = now(); got == want {
						return
					}
					if time.Now().After(deadline) {
						t.Fatalf("ends %+v, want %+v as with no failure", got, want)
					}
				}
			})
		}
	}
}
