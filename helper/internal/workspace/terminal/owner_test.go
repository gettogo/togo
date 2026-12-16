package terminal

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
)

// A conversation taken up in another terminal belongs to that terminal's
// session: the record and the binding name it, not the one it left.
func TestAConversationResumedElsewhereMovesWithIt(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "n", 0)
	id := ConversationID(host, "s1", "n")
	r.term.SessionChanged(session.Session{ID: "s1", Agent: "codex", Cwd: "/w", Status: "ended", Managed: true})
	r.flush()
	if read(t, r.st).convs[id].Availability != "ended" {
		t.Fatal("the first terminal's agent did not end")
	}
	r.session("s2", "codex", "/w", 5)
	publishCodex(r, "s2", "n", 0, question("q", "turn"))
	c := read(t, r.st).convs[id]
	b, _ := r.term.Bind(t.Context(), id)
	if b.SessionID != "s2" || c.SessionID != "s2" || b.Incarnation.PID != 5 {
		t.Fatalf("record names session %s, binding %s with pid %d", c.SessionID, b.SessionID, b.Incarnation.PID)
	}
}

// After a restart that found the first conversation by its name, a new
// chat not named yet is a conversation of its own.
func TestANewChatAfterARestartIsNotTheFirstOne(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, dir, Options{})
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "", 0)
	publishCodex(r, "s1", "first", 0)
	r.close()
	r = newRig(t, dir, Options{})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "first", 0)
	publishCodex(r, "s1", "", 1, question("q", "turn"))
	if st := read(t, r.st); len(st.convs) != 2 {
		t.Fatalf("%d conversations, want the first and the new chat", len(st.convs))
	}
}

// A chat named late with a name an older conversation has keeps its
// open question, under the same id, in that older conversation, and the
// provisional one points there.
func TestALateNameAlreadyTakenKeepsTheOpenQuestion(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, dir, Options{})
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "n", 0)
	old := ConversationID(host, "s1", "n")
	r.term.SessionChanged(session.Session{ID: "s1", Agent: "codex", Cwd: "/w", Status: "ended", Managed: true})
	r.flush()
	r.close()
	l := &live{}
	q := question("q", "turn")
	l.set(true, engine.Waiting{Session: "s2", Requests: []engine.WaitingRequest{{ID: "q", Item: q}}})
	r = newRig(t, dir, Options{Waiting: l.waiting})
	defer r.close()
	r.session("s2", "codex", "/w", 5)
	publishCodex(r, "s2", "", 0, q)
	first := openIn(read(t, r.st))
	if len(first) != 1 {
		t.Fatalf("open %v", first)
	}
	l.set(true, engine.Waiting{Session: "s2", Conversation: "n", Named: true, Requests: []engine.WaitingRequest{{ID: "q", Item: q}}})
	publishCodex(r, "s2", "n", 0, q)
	now := openIn(read(t, r.st))
	into, err := r.st.Current(t.Context(), ConversationID(host, "s2", ""))
	if err != nil || into != old || len(now) != 1 || now[0] != first[0] {
		t.Fatalf("provisional points to the older one: %v (%v); open %v, was %v", into == old, err, now, first)
	}
}
