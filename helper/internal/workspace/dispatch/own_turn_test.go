package dispatch

import (
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// The person's first send is entered and proven in the agent's record
// before the projection has counted anything of it. A second "now" send
// is admitted on that look, and while it waits for the writer the
// projection counts what came since. Only the first send's own turn,
// however many times it began and ended, lets the second go; anything
// else ends the wait as something the person did not see.
func TestOnlyTheLanesOwnTurnShowingLateLetsTheSendGo(t *testing.T) {
	type since struct {
		events uint64
		last   func(first string, base uint64) terminal.TurnCount
	}
	own := func(n uint64) func(string, uint64) terminal.TurnCount {
		return func(first string, base uint64) terminal.TurnCount {
			return terminal.TurnCount{Native: "turn-own", Prompt: first, First: base + 1, Count: n}
		}
	}
	for _, c := range []struct {
		name  string
		start uint64 // the count the first send is entered on
		reset bool   // the count starts again before the second send
		since since
		goes  bool
	}{
		{name: "own turn", since: since{2, own(2)}, goes: true},
		{name: "own turn that ran again", since: since{4, own(4)}, goes: true},
		{name: "own turn and a question", since: since{4, own(2)}},
		{name: "own turn and another", since: since{4, func(_ string, base uint64) terminal.TurnCount {
			return terminal.TurnCount{Native: "turn-other", Prompt: "elsewhere", First: base + 3, Count: 2}
		}}},
		{name: "no turn of its own, another device's", since: since{2, func(_ string, base uint64) terminal.TurnCount {
			return terminal.TurnCount{Native: "turn-other", Prompt: "elsewhere", First: base + 1, Count: 2}
		}}},
		{name: "no turn of its own, a question at the terminal", since: since{2, func(string, uint64) terminal.TurnCount {
			return terminal.TurnCount{}
		}}},
		{name: "count started again", start: 5, reset: true, since: since{2, func(_ string, base uint64) terminal.TurnCount {
			return terminal.TurnCount{Native: "turn-new", Prompt: "elsewhere", First: base + 1, Count: 2}
		}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, f, s, l := waitRig(t)
			b := r.bind.b
			b.Events = c.start
			f.set(b)
			first := sendNow(t, s, "first", "first")
			r.waitStatus(t, "first", "applied")
			if c.reset {
				// A new count for the same conversation: nothing of the
				// first send is in it.
				b.Events = 0
				f.set(b)
			}
			l.writing.Lock()
			sendNow(t, s, "second", "second")
			caught := b
			caught.Events += c.since.events
			caught.Read += int64(c.since.events)
			caught.LastTurn = c.since.last(first.MessageID, b.Events)
			f.set(caught)
			l.writing.Unlock()
			want, typed := "withdrawn", []string{"first"}
			if c.goes {
				want, typed = "applied", []string{"first", "second"}
			}
			r.waitStatus(t, "second", want)
			time.Sleep(nowPatience / 5)
			if got := r.Term.Submitted(); !slices.Equal(got, typed) {
				t.Fatal("typed", got)
			}
		})
	}
}
