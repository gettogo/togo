package terminal

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

var piTurns = []sessiongen.Turn{{Say: 20, Tools: 1, Output: 30}, {Say: 20}}

// piRig starts the real engine over a generated Pi session, watched by
// term when it is not nil.
func piRig(t *testing.T, term *Terminal) (*sessiongen.Layout, *enginetest.Rig) {
	t.Helper()
	return piRigWith(t, term, piTurns)
}

// piRigTurns is piRig over the given turns.
func piRigTurns(t *testing.T, term *Terminal, turns []sessiongen.Turn) *enginetest.Rig {
	t.Helper()
	_, r := piRigWith(t, term, turns)
	return r
}

func piRigWith(t *testing.T, term *Terminal, turns []sessiongen.Turn) (*sessiongen.Layout, *enginetest.Rig) {
	t.Helper()
	e := support.NewEnv(t, 10*time.Minute)
	l, err := sessiongen.Write(e.Home, &sessiongen.Pi{}, sessiongen.Script{Seed: 31, Start: e.Start, Cwd: e.Cwd, Turns: turns})
	if err != nil {
		t.Fatal(err)
	}
	r := e.RigMod(t, "pi", func(o *enginetest.Options) {
		o.PanePIDs = support.ProcsOf(t)
		if term != nil {
			o.Observer = term
		}
	})
	return l, r
}

type shown struct{ id, kind, text, state string }

func chatOf(st enginetest.State) []shown {
	var out []shown
	for _, it := range st.Items {
		s := shown{id: it.ID, kind: it.Kind}
		switch {
		case it.User != nil:
			s.text = it.User.Text
		case it.Assistant != nil:
			s.text = it.Assistant.Text
		case it.Turn != nil:
			s.state = it.Turn.State
		case it.Tool != nil:
			s.state = it.Tool.State
		}
		out = append(out, s)
	}
	return out
}

// A version 1 chat shows the same thing with the workspace watching and
// without it; the store gets the same conversation; a helper restart and a
// /new keep every id and history.
func TestEngineChatWithTheWorkspace(t *testing.T) {
	_, plain := piRig(t, nil)
	without := chatOf(support.SettleUntil(plain, 2))

	r := newRig(t, t.TempDir(), Options{Page: 3})
	defer r.close()
	l, watched := piRig(t, r.term)
	with := chatOf(support.SettleUntil(watched, 2))
	if len(with) != len(without) || len(with) == 0 {
		t.Fatalf("%d items with the workspace, %d without", len(with), len(without))
	}
	for i := range with {
		if with[i] != without[i] {
			t.Fatalf("item %d: %+v with the workspace, %+v without", i, with[i], without[i])
		}
	}

	r.flush()
	first := read(t, r.st)
	if len(first.convs) != 1 {
		t.Fatalf("%d conversations", len(first.convs))
	}
	var conv string
	for id := range first.convs {
		conv = id
	}
	turns := 0
	for _, s := range with {
		if s.kind == harness.KindTurn {
			turns++
		}
	}
	if n := len(first.messages[conv]); n != len(with)-turns {
		t.Fatalf("%d messages for %d items and %d turns", n, len(with), turns)
	}

	watched.Restart()
	support.SettleUntil(watched, 2)
	r.flush()
	sameMessages(t, first, read(t, r.st))

	support.Now(l)
	if err := l.Append(sessiongen.Turn{New: true, Say: 20}); err != nil {
		t.Fatal(err)
	}
	var after state
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		r.flush()
		if after = read(t, r.st); len(after.convs) == 2 {
			break
		}
	}
	if len(after.convs) != 2 || after.convs[conv].Availability != "offline" || len(after.messages[conv]) != len(first.messages[conv]) {
		t.Fatalf("after /new: %d conversations, the first %+v", len(after.convs), after.convs[conv])
	}
	b, err := r.term.Bind(context.Background(), conv)
	if err != nil || b.Complete {
		t.Fatalf("left conversation's binding %+v %v", b, err)
	}
}

// An agent that exits mid-turn ends that turn in the record too: the
// engine closes it itself, since the agent wrote no end.
func TestExitMidTurnEndsTheRun(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{})
	defer r.close()
	l, er := piRig(t, r.term)
	support.SettleUntil(er, 2)
	f, err := os.OpenFile(l.Mains[len(l.Mains)-1], os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	fmt.Fprintf(f, `{"type":"message","id":"open0001","parentId":null,"timestamp":%q,"message":{"role":"user","content":"Go on","timestamp":%d}}`+"\n",
		at.Format(time.RFC3339Nano), at.UnixMilli())
	f.Close()
	running := func() string {
		r.flush()
		for _, c := range read(t, r.st).convs {
			return c.ActiveRunID
		}
		return ""
	}
	for deadline := time.Now().Add(10 * time.Second); running() == "" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
	}
	if running() == "" {
		t.Fatal("the open turn never ran in the record")
	}
	er.Exit()
	for deadline := time.Now().Add(10 * time.Second); running() != "" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
	}
	if running() != "" {
		t.Fatal("the turn the exit ended still runs in the record")
	}
}
