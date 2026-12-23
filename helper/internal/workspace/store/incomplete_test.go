package store

import (
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// permissions are a permission's targets as the helper records them, and
// whether a person was shown enough of each to agree to it.
func permissions() map[string]struct {
	action workspace.Action
	whole  bool
} {
	command := func(change func(*workspace.Action)) workspace.Action {
		a := workspace.Action{Kind: "question", SubjectKind: wire.SubjectCommand, Target: "shop", Command: "cat list", Source: wire.SourceHook}
		change(&a)
		return a
	}
	return map[string]struct {
		action workspace.Action
		whole  bool
	}{
		"whole": {command(func(*workspace.Action) {}), true},
		"missing": {workspace.Action{Kind: "question", SubjectKind: wire.SubjectText, Target: "No request text supplied",
			Source: wire.SourceMissing}, false},
		"cut by one byte": {command(func(a *workspace.Action) { a.OmittedBytes = 1 }), false},
		"only a marker":   {command(func(a *workspace.Action) { a.Command, a.Redacted = "[redacted]", true }), false},
		"partly hidden":   {command(func(a *workspace.Action) { a.Command, a.Redacted = "TOKEN=[redacted] ./deploy", true }), true},
	}
}

// Whatever a client offers or sends, a request not shown whole takes only
// a deny. The choices here are recorded unfiltered: the store does not
// rely on the reader either.
func TestARequestNotShownWholeTakesOnlyADeny(t *testing.T) {
	choices := []workspace.Choice{{ID: "once", Label: "Allow once", Role: workspace.RoleAllow},
		{ID: "always", Label: "Always allow", Role: workspace.RoleOther}, {ID: "old", Label: "Deny"},
		{ID: "reject", Label: "Deny", Role: workspace.RoleDeny}}
	for name, tc := range permissions() {
		for _, c := range choices {
			t.Run(name+"/"+c.ID, func(t *testing.T) {
				s, _ := openTest(t)
				recovered(t, s)
				seedConversation(t, s, "c1")
				f := newFeed(s, "c1")
				id := openRequest(t, f, "q")
				f.read(t, 1, Reading{Requests: []RequestUpdate{{RunNative: "u1", Native: "q", Question: "Allow?", Action: tc.action,
					Choices: choices, ResponseMode: "live", State: "open"}}})
				r := answer(t, s, "k", id, c.ID)
				if want := tc.whole || c.Role == workspace.RoleDeny; (r.State == "accepted") != want {
					t.Fatalf("%s/%s", r.State, r.Reason)
				} else if !want && !strings.Contains(r.Reason, "terminal") {
					t.Fatalf("refused without saying why: %q", r.Reason)
				}
			})
		}
	}
}

// Readers that did not agree to forms.v1 refuse a record with a field they
// do not know: they get neither.
func TestOnlyANegotiatedStreamGetsRolesAndReasons(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	id := openRequest(t, f, "q")
	u := RequestUpdate{RunNative: "u1", Native: "q", Question: "Ready?", Action: permissions()["whole"].action, ResponseMode: "terminal", State: "open",
		Choices: []workspace.Choice{{ID: "keep", Label: "No", Role: workspace.RoleDeny}}, Unanswerable: "Answer it in the terminal."}
	f.read(t, 1, Reading{Requests: []RequestUpdate{u}})
	read := func(forms bool) *workspace.Request {
		page := must[workspace.Page](t)(s.Snapshot(ctx, SnapshotRequest{Forms: forms}))
		for _, it := range page.Items {
			if q, ok := it.(*workspace.Request); ok && q.ID == id {
				return q
			}
		}
		t.Fatal("no request")
		return nil
	}
	if q := read(false); q.Unanswerable != "" || q.Choices[0].Role != "" {
		t.Fatalf("an older reader got %+v", q)
	}
	q := read(true)
	if q.Unanswerable != u.Unanswerable || q.Choices[0].Role != workspace.RoleDeny {
		t.Fatalf("got %+v", q)
	}
	// Only the reason changes: a new revision of the same request.
	u.Unanswerable = "Answer it there."
	f.read(t, 1, Reading{Requests: []RequestUpdate{u}})
	if next := read(true); next.Unanswerable != u.Unanswerable || next.Rev == q.Rev {
		t.Fatalf("got %+v", next)
	}
}
