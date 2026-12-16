package terminal

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness/engine"
)

// childEnv names the store folder and how many batches a helper process
// started by TestRestartMidTurnInANewProcess publishes before it is killed.
const childEnv = "TOGO_TERMINAL_RESTART_CHILD"

// midTurn is the first point in the recorded Pi session where a turn runs.
func midTurn(t testing.TB, batches []engine.Published) int {
	for i, p := range batches {
		for _, it := range p.Items {
			if u, ok := runOf(it); ok && u.EndedAt.IsZero() && i+1 < len(batches) {
				return i + 1
			}
		}
	}
	t.Fatal("the recording has no running turn")
	return 0
}

// The helper process is killed in the middle of a turn. The next one reads
// the agent's records from their start: no id, position or time changes,
// nothing is written twice, and the turn that was running ends.
func TestRestartMidTurnInANewProcess(t *testing.T) {
	if spec := os.Getenv(childEnv); spec != "" {
		restartChild(t, spec)
		return
	}
	dir := t.TempDir()
	batches := piBatches(t, "s1")
	k := midTurn(t, batches)
	cmd := exec.Command(os.Args[0], "-test.run=^TestRestartMidTurnInANewProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), childEnv+"="+strconv.Itoa(k)+":"+dir)
	out, err := cmd.CombinedOutput()
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGKILL {
		t.Fatalf("the first helper was not killed: %v\n%s", err, out)
	}

	st := openStore(t, dir)
	before := read(t, st)
	id := ConversationID(host, "s1", piHeader)
	c := before.convs[id]
	if c == nil || c.ActiveRunID == "" {
		t.Fatalf("no turn running when the helper died: %+v", c)
	}
	st.Close()

	r := newRig(t, dir, Options{Page: 4})
	defer r.close()
	r.session("s1", "pi", "/Users/user/proj", 10)
	for i := range batches {
		batches[i].Restoring = i < k
	}
	publish(r.term, batches)
	r.flush()
	after := read(t, r.st)
	for i, m := range before.messages[id] {
		g := after.messages[id][i]
		if g.ID != m.ID || g.Position != m.Position || !g.At.Equal(m.At) {
			t.Fatalf("message %d was %s/%s/%s, now %s/%s/%s", i, m.ID, m.Position, m.At, g.ID, g.Position, g.At)
		}
	}
	msgs, _ := expected(batches)
	if len(after.messages[id]) != len(msgs[piHeader]) {
		t.Fatalf("%d messages after the restart, want %d", len(after.messages[id]), len(msgs[piHeader]))
	}
	if a := after.convs[id]; a.ActiveRunID != "" || a.Generation != c.Generation {
		t.Fatalf("after the restart %+v", a)
	}
}

// restartChild is the first helper: it writes part of the session and is
// killed without a chance to tidy up.
func restartChild(t *testing.T, spec string) {
	var k int
	var dir string
	for i := range spec {
		if spec[i] == ':' {
			k, _ = strconv.Atoi(spec[:i])
			dir = spec[i+1:]
			break
		}
	}
	r := newRig(t, dir, Options{Page: 4})
	r.session("s1", "pi", "/Users/user/proj", 10)
	publish(r.term, piBatches(t, "s1")[:k])
	r.flush()
	syscall.Kill(os.Getpid(), syscall.SIGKILL)
	select {}
}
