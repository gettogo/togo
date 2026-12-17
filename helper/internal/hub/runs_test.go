package hub_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/gettogo/togo/helper/internal/hub"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/tmux/tmuxtest"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A removal names the start of the session it is about. Once a restore
// published a later start of the id, a removal of the earlier one, as a
// listing taken before the restore sends it, reaches no consumer; a
// removal of the start known does.
func TestALateRemovalIsNotPublished(t *testing.T) {
	h := hub.New(&session.Service{Tmux: tmuxtest.New(t)}, nil)
	var removed []int
	h.OnEvent(func(ev wire.Event) {
		if ev.Kind == wire.EventSessionRemoved {
			removed = append(removed, ev.Payload.(wire.SessionRemovedEvent).Run)
		}
	})
	id := "s_restored01"
	h.Publish(wire.EventSessionRemoved, &id, wire.SessionRemovedEvent{Run: 1})
	h.PublishSession(session.Session{ID: id, Managed: true, Run: 2})
	if !h.Later(id, 1) || h.Later(id, 2) {
		t.Fatalf("Later(1) %t, Later(2) %t; want true, false", h.Later(id, 1), h.Later(id, 2))
	}
	h.Publish(wire.EventSessionRemoved, &id, wire.SessionRemovedEvent{Run: 1})
	h.Publish(wire.EventSessionRemoved, &id, wire.SessionRemovedEvent{Run: 2})
	if len(removed) != 2 || removed[0] != 1 || removed[1] != 2 {
		t.Fatalf("removals published %v, want [1 2]", removed)
	}
}

// A later start whose session event comes before any removal of the
// start it replaces is a replacement by itself: every consumer sees the
// earlier start removed first, once, and the late removal never.
func TestALaterStartRemovesTheEarlierOneFirst(t *testing.T) {
	for name, removedFirst := range map[string]bool{"no removal": false, "removal first": true} {
		t.Run(name, func(t *testing.T) {
			h := hub.New(&session.Service{Tmux: tmuxtest.New(t)}, nil)
			var seen []string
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
			if removedFirst {
				h.Publish(wire.EventSessionRemoved, &id, wire.SessionRemovedEvent{Run: 1})
			}
			h.PublishSession(session.Session{ID: id, Managed: true, Run: 2})
			h.Publish(wire.EventSessionRemoved, &id, wire.SessionRemovedEvent{Run: 1})
			want := []string{"start 1", "removed 1", "start 2"}
			if !slices.Equal(seen, want) {
				t.Fatalf("consumers saw %v, want %v", seen, want)
			}
		})
	}
}

// Over the wire a later start that comes first is only its session
// event, with the next seq: the removal the hub makes up for its own
// consumers would close a person's view of the session in the app. A
// genuine removal still goes out.
func TestAMadeUpRemovalStaysOffTheWire(t *testing.T) {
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
