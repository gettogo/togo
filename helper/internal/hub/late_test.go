package hub_test

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/hub"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/starts"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A decoration of start 1, read before start 2 began and handed in after,
// must not lend start 2 the mute and exit of start 1.
func TestALateDecorationLeavesTheNextStartClean(t *testing.T) {
	reg := starts.New()
	h := hub.New(&session.Service{Starts: reg}, nil)
	a := session.Session{ID: "s_restored02", Managed: true, Run: 1, Muted: true, SavedExit: &session.SavedExit{Status: wire.StatusEnded}}
	b := session.Session{ID: a.ID, Managed: true, Run: 2}
	h.PublishSession(a)
	reg.Begin(a.ID, 2)
	h.Decorate([]session.Session{a})
	got := h.PublishSession(b)
	if got.Muted || got.Exit != nil {
		t.Fatalf("start %d inherits mute=%v status=%v exit=%v", got.Run, got.Muted, got.Status, got.Exit)
	}
}

// The caller of session.create gets the id of what it made, also when that
// start ended before the answer was built.
func TestSessionCreateAnswersWithAnEndedStart(t *testing.T) {
	reg := starts.New()
	h := hub.New(&session.Service{Starts: reg}, nil)
	a := session.Session{ID: "s_restored02", Managed: true, Run: 1}
	reg.Begin(a.ID, 1)
	reg.Confirm(a.ID, 1)
	mark := reg.Mark()
	if _, ended, _ := reg.Gone(a.ID, mark); !ended {
		t.Fatal("setup")
	}
	h.Publish(wire.EventSessionRemoved, &a.ID, wire.SessionRemovedEvent{Run: 1})
	got := h.PublishSession(a)
	if got.ID != a.ID {
		t.Fatalf("session.create returns id=%q", got.ID)
	}
}

// A rename read before the person removed the session, published after,
// does not bring it back.
func TestALateRenameOfAForgottenIDStaysOff(t *testing.T) {
	reg := starts.New()
	h := hub.New(&session.Service{Starts: reg}, nil)
	a := session.Session{ID: "s_restored02", Managed: true, Run: 1}
	h.PublishSession(a)
	reg.End(a.ID, 1)
	reg.Forget(a.ID)
	reg.Mark()
	appeared := false
	h.OnEvent(func(ev wire.Event) {
		if ev.Kind == wire.EventSession {
			appeared = true
		}
	})
	h.PublishSession(a)
	if appeared {
		t.Fatalf("old rename reappeared")
	}
}
