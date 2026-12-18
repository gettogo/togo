package terminal

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
)

// woken waits for ch to close, as a deliverer waiting for a change does.
func woken(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s woke nobody", what)
	}
}

// The conversations live agents serve now, and a hint each time that list
// may have changed: a relaunch, a /new, an end and a removal each wake a
// waiter and change the list.
func TestOnlineAndChanged(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{})
	defer r.close()
	r.session("s1", "pi", "/p", 10)
	user := []harness.Item{{ID: "u1", Kind: harness.KindUser, At: t0, User: &harness.UserBody{Text: "hi", Source: "desk"}}}
	pub := func(native string, gen uint64) {
		r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: native, Named: true, Generation: gen, Mapped: true, Items: user})
	}
	ch := r.term.Changed()
	pub("c1", 0)
	woken(t, "the first conversation", ch)
	r.flush()
	first := r.term.Online()
	if len(first) != 1 || first[0].ConversationID != ConversationID(host, "s1", "c1") || first[0].SessionID != "s1" || first[0].Agent != "pi" {
		t.Fatalf("online %+v", first)
	}
	steps := []struct {
		name string
		do   func()
		want func([]Ready) bool
	}{
		{"a relaunch", func() {
			r.session("s1", "pi", "/p", 20)
			r.term.SessionChanged(session.Session{ID: "s1", Name: "s1", Agent: "pi", Cwd: "/p", Status: "running", Managed: true})
		}, func(o []Ready) bool { return len(o) == 1 && o[0].Generation != first[0].Generation }},
		{"a /new", func() { pub("c2", 1) }, func(o []Ready) bool {
			return len(o) == 1 && o[0].ConversationID == ConversationID(host, "s1", "c2")
		}},
		{"an end", func() {
			r.term.SessionChanged(session.Session{ID: "s1", Name: "s1", Agent: "pi", Cwd: "/p", Status: "ended", Managed: true})
		}, func(o []Ready) bool { return len(o) == 0 }},
	}
	for _, s := range steps {
		ch := r.term.Changed()
		s.do()
		woken(t, s.name, ch)
		r.flush()
		if got := r.term.Online(); !s.want(got) {
			t.Fatalf("after %s: online %+v", s.name, got)
		}
	}
	r.session("s2", "pi", "/p", 30)
	r.term.Published(engine.Published{Session: "s2", Adapter: "pi", Conversation: "c3", Named: true, Mapped: true, Items: user})
	r.flush()
	ch = r.term.Changed()
	r.term.SessionRemoved("s2", 0)
	woken(t, "a removal", ch)
	r.flush()
	if got := r.term.Online(); len(got) != 0 {
		t.Fatalf("after a removal: online %+v", got)
	}
}
