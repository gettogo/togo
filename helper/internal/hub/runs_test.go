package hub_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/gettogo/togo/helper/internal/hub"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/starts"
	"github.com/gettogo/togo/helper/internal/tmux/tmuxtest"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A later start of the id comes after the earlier one, with the earlier
// one's removal before it, after it or never. Consumers see the removal
// only when it came first; the owners of state hear the end of start 1
// exactly once, before start 2 is published.
func TestALaterStartEndsTheEarlierOneOnce(t *testing.T) {
	for _, removal := range []string{"none", "first", "late"} {
		t.Run(removal, func(t *testing.T) {
			reg := starts.New()
			var seen []string
			reg.Own(func(_ string, n int) { seen = append(seen, fmt.Sprintf("end %d", n)) })
			h := hub.New(&session.Service{Tmux: tmuxtest.New(t), Starts: reg}, nil)
			h.OnEvent(func(ev wire.Event) {
				switch p := ev.Payload.(type) {
				case wire.SessionRemovedEvent:
					seen = append(seen, fmt.Sprintf("removed %d", p.Run))
				case wire.SessionEvent:
					seen = append(seen, fmt.Sprintf("start %d", p.Session.(session.Session).Run))
				}
			})
			id := "s_restored02"
			h.PublishSession(session.Session{ID: id, Managed: true, Run: 1})
			want := []string{"start 1", "end 1", "start 2"}
			if removal == "first" {
				h.Publish(wire.EventSessionRemoved, &id, wire.SessionRemovedEvent{Run: 1})
				want = []string{"start 1", "end 1", "removed 1", "start 2"}
			}
			h.PublishSession(session.Session{ID: id, Managed: true, Run: 2})
			if removal == "late" {
				h.Publish(wire.EventSessionRemoved, &id, wire.SessionRemovedEvent{Run: 1})
			}
			if !slices.Equal(seen, want) {
				t.Fatalf("saw %v, want %v", seen, want)
			}
		})
	}
}

// Over the wire a later start that comes first is only its session
// event, with the next seq: a removal would close a person's view of the
// session in the app. A genuine removal still goes out.
func TestALaterStartIsOnlyItsSessionEventOnTheWire(t *testing.T) {
	for name, removedFirst := range map[string]bool{"no removal": false, "removal first": true} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			c := e.dial(t)
			last := c.subscribe(true)
			id := "s_restored03"
			want := []string{wire.EventSession}
			e.hub.PublishSession(session.Session{ID: id, Managed: true, Run: 1})
			if removedFirst {
				e.hub.Publish(wire.EventSessionRemoved, &id, wire.SessionRemovedEvent{Run: 1})
				want = append(want, wire.EventSessionRemoved)
			}
			e.hub.PublishSession(session.Session{ID: id, Managed: true, Run: 2})
			notify(e.hub, 1)
			want = append(want, wire.EventSession, wire.EventNotify)
			var got []string
			for range want {
				ev := c.event()
				if ev.Seq != last+1 {
					t.Fatalf("event seq %d after %d", ev.Seq, last)
				}
				last = ev.Seq
				got = append(got, ev.Kind)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("the wire carried %v, want %v", got, want)
			}
		})
	}
}
