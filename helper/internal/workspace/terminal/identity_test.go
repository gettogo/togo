package terminal

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/engine"
)

// setInc gives the session's agent process as the kernel reads it now.
func (r *rig) setInc(id string, inc Incarnation) {
	r.mu.Lock()
	r.inc[id] = inc
	r.mu.Unlock()
}

// withStarts has the rig read processes through the starts kept in dir.
func (r *rig) withStarts(dir string) *rig {
	r.mu.Lock()
	r.starts = NewStarts(filepath.Join(dir, "starts"))
	r.mu.Unlock()
	return r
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

// helper starts a helper process over dir whose kernel reads inc.
func helper(t *testing.T, dir string, l *live, inc Incarnation, starts bool) *rig {
	r := newRig(t, dir, Options{Waiting: l.waiting})
	if starts {
		r.withStarts(dir)
	}
	r.session("s1", "codex", "/w", inc.PID)
	r.setInc("s1", inc)
	return r
}

// The clock is set while the agent waits on a question, so its process's
// wall start reads a second off: in the same helper and in each next one
// it is the same process, and the question stays open under its id.
func TestSettingTheClockKeepsTheQuestionOpen(t *testing.T) {
	dir := t.TempDir()
	l, ask := asking()
	inc := Incarnation{PID: 4, Started: t0.Add(4 * time.Second), Birth: "boot:404"}
	r := helper(t, dir, l, inc, true)
	ask(r)
	id, gen := openQuestion(t, r)
	for i, shift := range []time.Duration{-time.Second, time.Second, 2 * time.Second} {
		if i > 0 {
			r.close()
			r = helper(t, dir, l, inc, true)
		}
		inc.Started = inc.Started.Add(shift)
		r.setInc("s1", inc)
		ask(r)
		if got, g := openQuestion(t, r); got != id || g != gen {
			t.Fatalf("look %d: %s in %s, want %s in %s", i, got, g, id, gen)
		}
	}
	r.close()
}

// An earlier helper named the process by its start alone. The next one
// knows its birth too and keeps its generation, so the question on the
// screen stays open under its id, also once the clock is set after it.
func TestAnUpdateKeepsTheQuestionUnderItsID(t *testing.T) {
	dir := t.TempDir()
	l, ask := asking()
	inc := Incarnation{PID: 4, Started: t0.Add(4 * time.Second)}
	r := helper(t, dir, l, inc, false)
	ask(r)
	id, gen := openQuestion(t, r)
	r.close()

	inc.Birth = "boot:404"
	for i, shift := range []time.Duration{0, time.Second} {
		inc.Started = inc.Started.Add(shift)
		r = helper(t, dir, l, inc, true)
		ask(r)
		ask(r)
		if got, g := openQuestion(t, r); got != id || g != gen {
			t.Fatalf("helper %d after the update: %s in %s, want %s in %s", i, got, g, id, gen)
		}
		r.close()
	}
}

// The pid is given to another process, which started at other ticks but
// reads the same wall start: it is another process and a new generation,
// and the first one's question is closed, never kept for the stranger,
// also when the first one was recorded by an earlier helper.
func TestAReusedPidIsAnotherProcess(t *testing.T) {
	dir := t.TempDir()
	l, ask := asking()
	inc := Incarnation{PID: 4, Started: t0.Add(4 * time.Second)}
	r := helper(t, dir, l, inc, false)
	ask(r)
	r.close()
	inc.Birth = "boot:404"
	r = helper(t, dir, l, inc, true)
	defer r.close()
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

// Each look reads the wall start a second off the last, as while the
// clock is being set: the process is the same, and the question it waits
// on, known only from what it waits on, opens.
func TestAFlickeringStartStillOpensTheQuestion(t *testing.T) {
	l, _ := asking()
	r := helper(t, t.TempDir(), l, Incarnation{PID: 4, Started: t0.Add(4 * time.Second), Birth: "boot:404"}, false)
	defer r.close()
	r.mu.Lock()
	r.flicker = 1
	r.mu.Unlock()
	for range 3 {
		publishCodex(r, "s1", "n", 0)
	}
	openQuestion(t, r)
}
