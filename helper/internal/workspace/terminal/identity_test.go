package terminal

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/engine"
)

// setInc gives the session's agent process as the next lookup reads it.
func (r *rig) setInc(id string, inc Incarnation) {
	r.mu.Lock()
	r.inc[id] = inc
	r.mu.Unlock()
}

// asking is a Codex chat with one question the agent waits on.
func asking() (*live, func(*rig)) {
	l := &live{}
	q := question("q", "turn")
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n", Named: true, Requests: []engine.WaitingRequest{{ID: "q", Item: q}}})
	return l, func(r *rig) { publishCodex(r, "s1", "n", 0, q) }
}

// openQuestion is the one open request and the conversation's generation.
func openQuestion(t *testing.T, r *rig) (string, string) {
	t.Helper()
	st := read(t, r.st)
	open := openIn(st)
	if len(open) != 1 {
		t.Fatalf("open requests %v, want one", open)
	}
	return open[0], st.convs[ConversationID(host, "s1", "n")].Generation
}

// The clock is set while the agent waits on a question, so its process's
// wall start reads a second off: in the same helper and in the next one
// it is the same process, and the question stays open under its id.
func TestSettingTheClockKeepsTheQuestionOpen(t *testing.T) {
	dir := t.TempDir()
	l, ask := asking()
	inc := Incarnation{PID: 4, Started: t0.Add(4 * time.Second), Birth: "boot:404"}
	r := newRig(t, dir, Options{Waiting: l.waiting})
	r.session("s1", "codex", "/w", 4)
	r.setInc("s1", inc)
	ask(r)
	id, gen := openQuestion(t, r)

	inc.Started = inc.Started.Add(-time.Second)
	r.setInc("s1", inc)
	ask(r)
	if got, g := openQuestion(t, r); got != id || g != gen {
		t.Fatalf("after the clock was set: %s in %s, want %s in %s", got, g, id, gen)
	}
	r.close()

	inc.Started = inc.Started.Add(2 * time.Second)
	r = newRig(t, dir, Options{Waiting: l.waiting})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	r.setInc("s1", inc)
	ask(r)
	if got, g := openQuestion(t, r); got != id || g != gen {
		t.Fatalf("after a restart: %s in %s, want %s in %s", got, g, id, gen)
	}
}

// An earlier helper named the process by its start time alone. The next
// one names it by its birth and keeps the recorded generation, so the
// question on the screen stays open under its id.
func TestAnUpdateKeepsTheQuestionUnderItsID(t *testing.T) {
	dir := t.TempDir()
	l, ask := asking()
	old := Incarnation{PID: 4, Started: t0.Add(4 * time.Second)}
	r := newRig(t, dir, Options{Waiting: l.waiting})
	r.session("s1", "codex", "/w", 4)
	r.setInc("s1", old)
	ask(r)
	id, gen := openQuestion(t, r)
	r.close()

	r = newRig(t, dir, Options{Waiting: l.waiting})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	r.setInc("s1", Incarnation{PID: 4, Started: old.Started, Birth: "boot:404"})
	ask(r)
	ask(r)
	if got, g := openQuestion(t, r); got != id || g != gen {
		t.Fatalf("after the update: %s in %s, want %s in %s", got, g, id, gen)
	}
}

// The pid is given to another process, which started at other ticks but
// reads the same wall start: it is another process, a new generation, and
// the first one's question is closed, never answered by the stranger.
func TestAReusedPidIsAnotherProcess(t *testing.T) {
	l, ask := asking()
	r := newRig(t, t.TempDir(), Options{Waiting: l.waiting})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	inc := Incarnation{PID: 4, Started: t0.Add(4 * time.Second), Birth: "boot:404"}
	r.setInc("s1", inc)
	ask(r)
	id, gen := openQuestion(t, r)

	inc.Birth = "boot:405"
	r.setInc("s1", inc)
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n", Named: true})
	publishCodex(r, "s1", "n", 0)
	st := read(t, r.st)
	if g := st.convs[ConversationID(host, "s1", "n")].Generation; g == gen {
		t.Fatalf("the other process kept generation %s", g)
	}
	if q := st.requests[id]; q != nil && q.State == "open" {
		t.Fatalf("the first process's question is still open: %+v", q)
	}
}
