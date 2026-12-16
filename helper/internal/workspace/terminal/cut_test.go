package terminal

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A history is complete in the record only when the engine said it read to
// the end and every entry it read is written. Cut off before that (the
// session removed, its agent ended, the chat moved to another
// conversation) it is not complete, and what was taken in is still
// written.
func TestACutHistoryIsNeverComplete(t *testing.T) {
	cuts := map[string]func(r *rig){
		"removed": func(r *rig) { r.term.SessionRemoved("s1") },
		"ended": func(r *rig) {
			r.term.SessionChanged(session.Session{ID: "s1", Name: "s1", Agent: "pi", Cwd: "/w", Status: "ended", Managed: true})
		},
		"moved": func(r *rig) {
			p := loading("s1")
			p.Conversation = "n2"
			r.term.Published(p)
		},
	}
	reads := map[string]int{"nothing": 0, "part": 3, "all": 3}
	for cut, do := range cuts {
		for amount, n := range reads {
			t.Run(cut+"/"+amount, func(t *testing.T) {
				r := newRig(t, t.TempDir(), Options{Page: 2})
				defer r.close()
				r.session("s1", "pi", "/w", 10)
				r.term.Published(loading("s1", old(n, 0)...))
				if amount == "all" {
					r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: "n1", Named: true, History: engine.HistoryComplete})
				}
				do(r)
				r.flush()
				id := ConversationID(host, "s1", "n1")
				st := read(t, r.st)
				c := st.convs[id]
				if c == nil {
					t.Fatal("the conversation was never recorded")
				}
				if got := len(st.messages[id]); got != n {
					t.Fatalf("%d of the %d entries taken in were written", got, n)
				}
				switch {
				case amount == "all":
					if c.History != engine.HistoryComplete {
						t.Fatalf("history %q (%q), want complete: the engine read to the end", c.History, c.HistoryReason)
					}
				case c.History == engine.HistoryComplete:
					t.Fatalf("complete with %s read", amount)
				case cut != "ended" && (c.History != engine.HistoryUnavailable || c.HistoryReason == ""):
					// An agent that ended leaves its records to be read on.
					t.Fatalf("history %q (%q), want unavailable with a reason", c.History, c.HistoryReason)
				}
			})
		}
	}
}

// A record a helper left complete says nothing of what the agent wrote
// while no helper ran. Read again after a restart and cut off before the
// engine read to the end (removed, moved on, or an agent that ended while
// no helper ran), it is not complete again with entries missing.
func TestACutAfterARestartIsNeverComplete(t *testing.T) {
	opt := Options{Page: 2, Describe: describe("pi", false), Sessions: func(context.Context) ([]string, error) { return []string{"s1"}, nil },
		Pending: func(string) ([]wire.Approval, bool) { return nil, true }}
	cuts := map[string]func(r *rig){
		"removed": func(r *rig) { r.term.SessionRemoved("s1") },
		"moved": func(r *rig) {
			p := loading("s1")
			p.Conversation = "n2"
			r.term.Published(p)
		},
		"ended": func(r *rig) {
			r.term.SessionChanged(session.Session{ID: "s1", Name: "s1", Agent: "pi", Cwd: "/w", Status: "ended", Managed: true})
		},
	}
	for cut, do := range cuts {
		for _, n := range []int{0, 2} {
			if cut == "ended" && n > 0 {
				continue // an agent that ended while no helper ran publishes nothing new
			}
			t.Run(fmt.Sprint(cut, n), func(t *testing.T) {
				dir := t.TempDir()
				r := newRig(t, dir, opt)
				r.session("s1", "pi", "/w", 10)
				p := loading("s1", old(3, 0)...)
				p.History = engine.HistoryComplete
				r.term.Published(p)
				r.flush()
				id, err := r.st.ConversationByNative(t.Context(), "pi", "n1", "s1")
				if err != nil {
					t.Fatal(err)
				}
				r.close()
				r = newRig(t, dir, opt)
				defer r.close()
				r.session("s1", "pi", "/w", 10)
				for deadline := time.Now().Add(5 * time.Second); read(t, r.st).convs[id].History != engine.HistoryLoading; time.Sleep(5 * time.Millisecond) {
					if r.flush(); time.Now().After(deadline) {
						t.Fatal("never loading after the restart")
					}
				}
				if n > 0 {
					r.term.Published(loading("s1", old(n, 3)...))
					r.flush()
				}
				do(r)
				r.flush()
				st := read(t, r.st)
				c := st.convs[id]
				if got := len(st.messages[id]); got != 3+n {
					t.Fatalf("%d entries recorded, want the %d taken in", got, 3+n)
				}
				if c.History != engine.HistoryUnavailable || c.HistoryReason == "" {
					t.Fatalf("history %q (%q) with %d of 10 entries, want unavailable with a reason", c.History, c.HistoryReason, 3+n)
				}
			})
		}
	}
}
