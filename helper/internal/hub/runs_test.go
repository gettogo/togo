package hub_test

import (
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
