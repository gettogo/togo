package terminal

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// A helper killed mid-turn leaves a source in the store. The next helper
// carries on that source instead of opening one of its own: the agent's
// records, read again from their start, go under a new identity that
// replaces the old, and the store still holds one source, the current one.
// It holds whether the new helper writes while the records are still read
// again or only after it has read them all.
func TestARestartCarriesOnTheSourceItLeft(t *testing.T) {
	for _, held := range []bool{false, true} {
		dir := t.TempDir()
		batches := piBatches(t, "s1")
		k := midTurn(t, batches)
		cmd := exec.Command(os.Args[0], "-test.run=^TestRestartMidTurnInANewProcess$", "-test.count=1")
		cmd.Env = append(os.Environ(), childEnv+"="+strconv.Itoa(k)+":"+dir)
		out, err := cmd.CombinedOutput()
		if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGKILL {
			t.Fatalf("the first helper was not killed: %v\n%s", err, out)
		}
		id := ConversationID(host, "s1", piHeader)
		st := openStore(t, dir)
		left, err := st.Sources(context.Background(), id)
		st.Close()
		if err != nil || len(left) != 1 || !left[0].Current || left[0].Position == 0 {
			t.Fatalf("source left by the killed helper: %+v, %v", left, err)
		}

		r := newRig(t, dir, Options{Page: 4})
		if held {
			// Nothing is written until every batch has been taken in.
			r.term.Attach(nil)
		}
		r.session("s1", "pi", "/Users/user/proj", 10)
		for i := range batches {
			batches[i].Restoring = i < k
		}
		publish(r.term, batches)
		if held {
			r.term.Attach(r.st)
		}
		r.flush()
		now, err := r.st.Sources(context.Background(), id)
		if err != nil || len(now) != 1 {
			t.Fatalf("held %v: sources after the restart: %+v, %v", held, now, err)
		}
		if now[0].Feed != left[0].Feed || now[0].Identity == left[0].Identity || !now[0].Current || now[0].Position == 0 {
			t.Fatalf("held %v: the restart did not carry on the source: before %+v, after %+v", held, left[0], now[0])
		}
		r.close()
	}
}

// What the conversation offers in the store is what its adapter can do,
// and nothing once the agent has ended.
func TestTheStoreOffersWhatTheAdapterCanDo(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{Describe: describe("pi", false)})
	defer r.close()
	r.session("s1", "pi", "/Users/user/proj", 10)
	publish(r.term, piBatches(t, "s1"))
	r.flush()
	id := ConversationID(host, "s1", piHeader)
	actions := func() []string {
		deadline := time.Now().Add(5 * time.Second)
		for {
			r.flush()
			if a := read(t, r.st).convs[id].Actions; len(a) > 0 || time.Now().After(deadline) {
				return a
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	got := actions()
	slices.Sort(got)
	if !slices.Equal(got, []string{"queue", "send"}) {
		t.Fatalf("pi conversation offers %v, want queue and send", got)
	}
	r.term.SessionRemoved("s1", 0)
	r.flush()
	if got := read(t, r.st).convs[id].Actions; len(got) != 0 {
		t.Fatalf("an ended conversation offers %v", got)
	}
}

// An agent that runs again as a new process starts a feed of its own:
// carrying on the old process's feed would make the store take the new
// process's entries for the old one's.
func TestANewAgentProcessStartsItsOwnSource(t *testing.T) {
	dir := t.TempDir()
	batches := piBatches(t, "s1")
	id := ConversationID(host, "s1", piHeader)
	r := newRig(t, dir, Options{Page: 4})
	r.session("s1", "pi", "/Users/user/proj", 10)
	publish(r.term, batches)
	r.flush()
	r.close()

	r = newRig(t, dir, Options{Page: 4})
	defer r.close()
	r.session("s1", "pi", "/Users/user/proj", 11)
	for i := range batches {
		batches[i].Restoring = true
	}
	publish(r.term, batches)
	r.flush()
	src, err := r.st.Sources(context.Background(), id)
	if err != nil || len(src) != 2 || src[0].Generation == src[1].Generation || !src[1].Current {
		t.Fatalf("sources after the agent ran again: %+v, %v", src, err)
	}
}
