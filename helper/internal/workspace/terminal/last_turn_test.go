package terminal

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
)

// The binding counts the newest turn with the prompt that began it and
// the events that are its own, whichever of the two items comes first and
// however often the turn runs again.
func TestTheBindingCountsTheNewestTurnAndItsPrompt(t *testing.T) {
	at := time.Unix(10, 0)
	turn := func(id, state string) harness.Item {
		return harness.Item{ID: id, TurnID: id, Kind: harness.KindTurn, At: at, Turn: &harness.TurnBody{State: state, Started: at}}
	}
	user := func(id, turn string) harness.Item {
		return harness.Item{ID: id, TurnID: turn, Kind: harness.KindUser, At: at, User: &harness.UserBody{Text: id}}
	}
	c := newConv("c1", "s1", "pi", "feed")
	apply := func(items ...harness.Item) TurnCount {
		c.apply(engine.Published{Mapped: true, Items: items}, nil, 100, t.Logf)
		return (&Terminal{}).bindingOf(c).LastTurn
	}
	if got := apply(turn("t1", harness.StateRunning), user("m1", "t1")); got != (TurnCount{"t1", "m1", 1, 1}) {
		t.Fatalf("begun: %+v", got)
	}
	if got := apply(turn("t1", harness.StateOK)); got != (TurnCount{"t1", "m1", 1, 2}) {
		t.Fatalf("ended: %+v", got)
	}
	apply(turn("t1", harness.StateRunning))
	if got := apply(turn("t1", harness.StateOK)); got != (TurnCount{"t1", "m1", 1, 4}) {
		t.Fatalf("ran again: %+v", got)
	}
	if got := apply(user("m2", "t2"), turn("t2", harness.StateOK)); got != (TurnCount{"t2", "m2", 5, 1}) {
		t.Fatalf("next, prompt first: %+v", got)
	}
	// The older turn changing again is not the newest turn's.
	if got := apply(turn("t1", harness.StateRunning)); got != (TurnCount{"t2", "m2", 5, 1}) || c.events != 6 {
		t.Fatalf("older turn: %+v, events %d", got, c.events)
	}
}

// A turn and its prompt published apart are joined in either order, the
// first prompt of a turn stays its prompt whatever later prompt is given
// the same turn, and a prompt seen under an older generation is not
// joined to a turn of the new one.
func TestATurnKeepsItsFirstPromptAcrossBatches(t *testing.T) {
	at := time.Unix(10, 0)
	turn := func(id string) harness.Item {
		return harness.Item{ID: id, TurnID: id, Kind: harness.KindTurn, At: at, Turn: &harness.TurnBody{State: harness.StateRunning, Started: at}}
	}
	user := func(id, turn string) harness.Item {
		return harness.Item{ID: id, TurnID: turn, Kind: harness.KindUser, At: at, User: &harness.UserBody{Text: id}}
	}
	for _, c := range []struct {
		name    string
		batches [][]harness.Item
		newGen  int // the generation changes before this batch, when > 0
		want    string
	}{
		{name: "turn first", batches: [][]harness.Item{{turn("t1")}, {user("m1", "t1")}}, want: "m1"},
		{name: "prompt first", batches: [][]harness.Item{{user("m1", "t1")}, {turn("t1")}}, want: "m1"},
		{name: "later prompt after the turn", batches: [][]harness.Item{{turn("t1"), user("m1", "t1")}, {user("m9", "t1")}}, want: "m1"},
		{name: "later prompt before the turn", batches: [][]harness.Item{{user("m1", "t1")}, {user("m9", "t1")}, {turn("t1")}}, want: "m1"},
		{name: "prompt of an older generation", batches: [][]harness.Item{{user("m1", "t1")}, {turn("t1")}}, newGen: 1, want: ""},
	} {
		v := newConv("c1", "s1", "opencode2", "feed")
		v.gen = "g1"
		for i, b := range c.batches {
			if c.newGen > 0 && i == c.newGen {
				v.gen = "g2"
			}
			v.apply(engine.Published{Mapped: true, Items: b}, nil, 100, t.Logf)
		}
		if got := (&Terminal{}).bindingOf(v).LastTurn; got.Native != "t1" || got.Prompt != c.want {
			t.Errorf("%s: %+v, want t1 with prompt %q", c.name, got, c.want)
		}
	}
}
