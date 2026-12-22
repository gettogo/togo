package hub_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

func TestSessionProjectListSubscribeAndChanges(t *testing.T) {
	e := newEnv(t)
	s := e.createShell(t)
	project := wire.SessionProject{ProjectName: "app", ProjectMark: &wire.ProjectMark{Mark: "kite", Tint: "grove"}}
	if got := e.list(t)[0]; got.ProjectName != "" || got.ProjectMark != nil {
		t.Fatal("project without a workspace")
	}
	e.hub.SetProject(s.ID, s.Run, project)
	if got := e.list(t)[0]; !reflect.DeepEqual(got.SessionProject, project) {
		t.Fatalf("session.list: %+v", got.SessionProject)
	}
	c := e.dial(t)
	res := c.call(wire.MethodEventsSubscribe, map[string]any{})
	var snapshot struct{ Sessions []session.Session }
	if err := json.Unmarshal(res["result"], &snapshot); err != nil || len(snapshot.Sessions) != 1 || !reflect.DeepEqual(snapshot.Sessions[0].SessionProject, project) {
		t.Fatalf("snapshot %s", res["result"])
	}
	for _, next := range []wire.SessionProject{{}, project} {
		e.hub.SetProject(s.ID, s.Run, next)
		ev := c.event()
		var payload struct{ Session session.Session }
		if err := json.Unmarshal(ev.Payload.(json.RawMessage), &payload); err != nil || ev.Kind != wire.EventSession ||
			payload.Session.ID != s.ID || !reflect.DeepEqual(payload.Session.SessionProject, next) {
			t.Fatalf("event %+v", ev)
		}
	}
	undo := e.hub.Relaunched(s.ID)
	if got := e.list(t)[0]; got.ProjectName != "" || got.ProjectMark != nil {
		t.Fatal("relaunch retained a project")
	}
	undo()
	if got := e.list(t)[0]; !reflect.DeepEqual(got.SessionProject, project) {
		t.Fatal("failed relaunch did not restore the project")
	}
}

func TestSessionProjectHiddenOnFirstExitEvent(t *testing.T) {
	for _, source := range []string{"observed", "restored"} {
		t.Run(source, func(t *testing.T) {
			e := newEnv(t)
			s := e.createShell(t)
			p := wire.SessionProject{ProjectName: "app", ProjectMark: &wire.ProjectMark{Mark: "kite", Tint: "grove"}}
			e.hub.SetProject(s.ID, s.Run, p)
			c := e.dial(t)
			c.subscribe(true)
			exit := &wire.SessionExit{Reason: wire.ExitReasonError}
			if source == "observed" {
				e.hub.SetExit(s.ID, wire.StatusFailed, exit)
			} else {
				e.hub.RestoreExit(s.ID, s.Run, wire.StatusFailed, exit)
			}
			ev := c.event()
			var payload struct{ Session session.Session }
			if err := json.Unmarshal(ev.Payload.(json.RawMessage), &payload); err != nil || ev.Kind != wire.EventSession {
				t.Fatalf("exit event %+v: %v", ev, err)
			}
			for _, got := range []session.Session{payload.Session, e.list(t)[0]} {
				if got.Status != wire.StatusFailed || got.Exit == nil || got.SessionProject != (wire.SessionProject{}) {
					t.Errorf("exit still carries project or lost exit: %+v", got)
				}
			}
		})
	}
}

func TestSessionProjectRelaunchUndoKeepsNewerUpdate(t *testing.T) {
	e := newEnv(t)
	s := e.createShell(t)
	for _, latest := range []wire.SessionProject{
		{ProjectName: "second", ProjectMark: &wire.ProjectMark{Mark: "harbor", Tint: "atlas"}},
		{},
	} {
		e.hub.SetProject(s.ID, s.Run, wire.SessionProject{ProjectName: "first", ProjectMark: &wire.ProjectMark{Mark: "kite", Tint: "grove"}})
		undo := e.hub.Relaunched(s.ID)
		e.hub.SetProject(s.ID, s.Run, latest)
		undo()
		if got := e.list(t)[0]; !reflect.DeepEqual(got.SessionProject, latest) {
			t.Errorf("relaunch undo restored %+v over newer %+v", got.SessionProject, latest)
		}
	}
}

func TestSessionProjectFailedRelaunchNotifiesSubscriber(t *testing.T) {
	e := newEnv(t)
	s := e.createShell(t)
	p := wire.SessionProject{ProjectName: "proj", ProjectMark: &wire.ProjectMark{Mark: "kite", Tint: "grove"}}
	e.hub.SetProject(s.ID, s.Run, p)
	undo := e.hub.Relaunched(s.ID)
	c := e.dial(t)
	c.subscribe(true)
	undo()
	ev := c.event()
	var payload struct{ Session session.Session }
	if err := json.Unmarshal(ev.Payload.(json.RawMessage), &payload); err != nil || ev.Kind != wire.EventSession ||
		payload.Session.ID != s.ID || !reflect.DeepEqual(payload.Session.SessionProject, p) {
		t.Fatalf("expected the restored project in the session event, got %+v", ev)
	}
}
