package hub_test

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/hub"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/tmux/tmuxtest"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Start 1 of an id is published, then start 2 of it, in the orders a
// restore can bring: start 2 died before it was published, start 1's
// look-up came back after start 2, start 1 left a status behind.
func TestTheStartsOfOneID(t *testing.T) {
	for _, tc := range []string{"dead start", "start 1 after 2", "status of start 1"} {
		t.Run(tc, func(t *testing.T) {
			h := hub.New(&session.Service{Tmux: tmuxtest.New(t)}, nil)
			id := "s_restored02"
			a := session.Session{ID: id, Managed: true, Run: 1}
			b := session.Session{ID: id, Managed: true, Run: 2}
			var events []string
			h.OnEvent(func(ev wire.Event) { events = append(events, ev.Kind) })
			h.PublishSession(a)
			switch tc {
			case "dead start":
				h.Publish(wire.EventSessionRemoved, &id, wire.SessionRemovedEvent{Run: 2})
				n := len(events)
				h.PublishSession(b)
				if len(events) > n {
					t.Fatalf("start 2 published after its own removal: %v", events)
				}
			case "start 1 after 2":
				h.PublishSession(b)
				n := len(events)
				h.PublishSession(a)
				if len(events) > n {
					t.Fatalf("start 1 published after start 2: %v", events)
				}
			case "status of start 1":
				h.SetStatus(id, "working", nil)
				h.ClearExit(id)
				if got := h.PublishSession(b); got.Status == "working" {
					t.Fatalf("start 2 took start 1's status %q", got.Status)
				}
			}
		})
	}
}
