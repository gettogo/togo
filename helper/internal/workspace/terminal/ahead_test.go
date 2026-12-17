package terminal

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
)

// ahead has the worker read what the session waits on before it takes
// the batches the engine published earlier: a hub event makes it look,
// as when its looks for the process held it up while they queued.
func ahead(r *rig) {
	r.term.SessionChanged(session.Session{ID: "s1", Name: "s1", Agent: "codex", Cwd: "/w", Status: "running", Managed: true})
	r.flush()
}

// onlineIn lists the session's conversations the store has online.
func onlineIn(t *testing.T, r *rig) []string {
	t.Helper()
	var out []string
	for id, c := range read(t, r.st).convs {
		if c.SessionID == "s1" && c.Availability == "online" {
			out = append(out, id)
		}
	}
	return out
}

// conversations counts the session's conversations in the store.
func conversations(t *testing.T, r *rig) int {
	t.Helper()
	n := 0
	for _, c := range read(t, r.st).convs {
		if c.SessionID == "s1" {
			n++
		}
	}
	return n
}

// What the session waits on already names its chat when an earlier batch
// that names none, only the status, is taken: it is the same chat. One
// conversation holds the turn and its question, whether the process is
// known, found only later, or found by a helper started again in between;
// and no empty one is left beside it.
func TestAChatReadAheadOfItsBatchesIsOneConversation(t *testing.T) {
	for name, tc := range map[string]struct{ known, restart bool }{
		"process known":               {true, false},
		"process found later":         {false, false},
		"process found after restart": {false, true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			l, items := liveTurn()
			r := newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd})
			r.session("s1", "codex", "/w", 4)
			inc := Incarnation{PID: 4, Started: t0.Add(4 * time.Second)}
			if !tc.known {
				r.noProcess("s1", 4)
			}
			ahead(r)
			if tc.restart {
				r.close()
				r = newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd})
				r.session("s1", "codex", "/w", 4)
				r.noProcess("s1", 4)
				ahead(r)
			}
			defer r.close()
			r.term.Published(engine.Published{Session: "s1", Adapter: "codex", Mapped: true, Status: &harness.StatusBlock{Model: "m"}})
			r.flush()
			publishCodex(r, "s1", "n", 0, items...)
			r.setInc("s1", inc)
			publishCodex(r, "s1", "n", 0)
			liveIn(t, r)
			if n := conversations(t, r); n != 1 {
				t.Fatalf("%d conversations for one chat, online %v", n, onlineIn(t, r))
			}
		})
	}
}

// A /new while the process is not known is a second chat: it stays a
// conversation of its own, and the first one is left.
func TestANewChatWhileTheProcessIsUnknownIsAnother(t *testing.T) {
	l, items := liveTurn()
	r := newRig(t, t.TempDir(), Options{Waiting: l.waiting, SourceEnd: atEnd})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	r.noProcess("s1", 4)
	ahead(r)
	publishCodex(r, "s1", "n", 0, items...)
	quiet(l)
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n2", Named: true})
	publishCodex(r, "s1", "n2", 0, harness.Item{ID: "u2", Kind: harness.KindUser, At: t0, User: &harness.UserBody{Text: "again", Source: "desk"}})
	if n := conversations(t, r); n != 2 {
		t.Fatalf("%d conversations after a /new, want 2", n)
	}
	if on := onlineIn(t, r); len(on) != 1 || on[0] != ConversationID(host, "s1", "n2") {
		t.Fatalf("online %v, want only the new chat", on)
	}
}
