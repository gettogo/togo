package terminal

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

func TestSessionProjectFollowsConversationAndMark(t *testing.T) {
	changes := make(chan wire.SessionProject, 16)
	r := newRig(t, t.TempDir(), Options{ProjectChanged: func(_ string, _ int, project wire.SessionProject) {
		changes <- project
	}})
	defer r.close()
	want := func(project wire.SessionProject) {
		t.Helper()
		select {
		case got := <-changes:
			if !reflect.DeepEqual(got, project) {
				t.Fatalf("got %+v, want %+v", got, project)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("no update, wanted %+v", project)
		}
	}
	r.session("s1", "codex", "/work/app", 4)
	publishCodex(r, "s1", "A", 0)
	first := read(t, r.st).convs[r.shown("s1")]
	if first.ProjectName != "app" || first.ProjectMark == nil {
		t.Fatal("workspace has no project")
	}
	want(wire.SessionProject{ProjectName: first.ProjectName, ProjectMark: first.ProjectMark})
	if _, err := r.st.Accept(context.Background(), "desktop", "m1", store.SetMark{ProjectID: first.ProjectID, Mark: "kite", Tint: "grove"}); err != nil {
		t.Fatal(err)
	}
	marked := wire.SessionProject{ProjectName: "app", ProjectMark: &wire.ProjectMark{Mark: "kite", Tint: "grove"}}
	want(marked)
	r.session("s1", "codex", "/work/second", 4)
	r.term.SessionChanged(r.info["s1"])
	publishCodex(r, "s1", "B", 1)
	want(wire.SessionProject{})
	second := read(t, r.st).convs[r.shown("s1")]
	if second.ProjectName != "second" || second.ProjectMark == nil {
		t.Fatal("new conversation has no project")
	}
	want(wire.SessionProject{ProjectName: second.ProjectName, ProjectMark: second.ProjectMark})
	publishCodex(r, "s1", "A", 2)
	want(wire.SessionProject{})
	want(marked)
	r.noProcess("s1", 0)
	r.term.AgentRelaunched("s1")
	r.flush()
	want(wire.SessionProject{})
}
