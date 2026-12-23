package store

import (
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

func placeAction(change func(*wire.ShellCall)) workspace.Action {
	c := wire.ShellCall{Command: "make", Folder: "/w/shop"}
	change(&c)
	return workspace.Action{Kind: "command", Target: "shop", Command: "make", Source: wire.SourceDialog,
		Place: inspection.PlaceOf(c), Elsewhere: inspection.Elsewhere(c)}
}

var placeChoices = []workspace.Choice{{ID: "once", Label: "Allow once", Role: workspace.RoleAllow}, {ID: "reject", Label: "Deny", Role: workspace.RoleDeny}}

func placeRequest(a workspace.Action) Reading {
	return Reading{Requests: []RequestUpdate{{RunNative: "u1", Native: "q", Question: "Allow?", Action: a, Choices: placeChoices, ResponseMode: "live", State: "open"}}}
}

// What each client may answer, whatever it sends, and what it is told.
func TestWhereACommandRunsDecidesWhoMayAllowIt(t *testing.T) {
	set := func(v ...wire.CallVar) func(*wire.ShellCall) { return func(c *wire.ShellCall) { c.Env = v } }
	for name, tc := range map[string]struct {
		action     workspace.Action
		old, shown string // why an approval is refused
	}{
		"nothing set":        {placeAction(func(*wire.ShellCall) {}), "", ""},
		"its own folder":     {placeAction(func(c *wire.ShellCall) { c.Cwd = "/w/shop" }), "", ""},
		"another folder":     {placeAction(func(c *wire.ShellCall) { c.Cwd = "/etc" }), inspection.NotShownPlace, ""},
		"a variable":         {placeAction(set(wire.CallVar{Name: "A", Value: "1"})), inspection.NotShownPlace, ""},
		"a hidden value":     {placeAction(set(wire.CallVar{Name: "TOKEN", Value: "abc"})), inspection.NotShownPlace, ""},
		"a hidden name":      {placeAction(set(wire.CallVar{Name: "A", Value: "1"}, wire.CallVar{Name: "[redacted]", Value: "1"})), inspection.NotShownPlace, inspection.NotWhole},
		"a hidden folder":    {placeAction(func(c *wire.ShellCall) { c.Cwd = "[redacted]" }), inspection.NotShownPlace, inspection.NotWhole},
		"cut, not elsewhere": {placeAction(func(c *wire.ShellCall) { c.Cwd = strings.Repeat("./", 3000) }), inspection.NotWhole, inspection.NotWhole},
		"an odd value":       {placeAction(func(c *wire.ShellCall) { c.Odd = true }), inspection.NotShownPlace, inspection.NotWhole},
	} {
		for _, unseen := range []bool{true, false} {
			// What is offered is what is taken, in each shape of the record.
			// A client that is shown the place gets what the reader offered.
			for _, forms := range []bool{true, false} {
				if !unseen {
					continue
				}
				s, _ := openTest(t)
				recovered(t, s)
				seedConversation(t, s, "c1")
				f := newFeed(s, "c1")
				id := openRequest(t, f, "q")
				f.read(t, 1, placeRequest(tc.action))
				q := must[workspace.Item](t)(loadProjectedItem(s.read, ctx, kindRequest, id, 0, forms, false)).(*workspace.Request)
				only := tc.old != ""
				if offered := len(q.Choices); q.ResponseMode != "live" || only != (offered == 1) || q.Choices[offered-1].ID != "reject" {
					t.Errorf("%s, forms %v: offered %+v", name, forms, q.Choices)
				}
				if (q.Action.Place != wire.Place{}) || only != (q.Action.OmittedBytes > 0) {
					t.Errorf("%s, forms %v: sent %+v", name, forms, q.Action)
				}
			}
			for _, choice := range placeChoices {
				s, _ := openTest(t)
				recovered(t, s)
				seedConversation(t, s, "c1")
				f := newFeed(s, "c1")
				id := openRequest(t, f, "q")
				f.read(t, 1, placeRequest(tc.action))
				q := must[workspace.Item](t)(loadProjectedItem(s.read, ctx, kindRequest, id, 0, true, !unseen)).(*workspace.Request)
				r, err := s.Accept(ctx, "desk", "k", Answer{ConversationID: "c1", Generation: "g1", RunID: q.RunID, RequestID: id, RequestRev: q.Rev, ChoiceID: choice.ID, PlaceUnseen: unseen})
				if err != nil {
					t.Fatal(err)
				}
				why := tc.shown
				if unseen {
					why = tc.old
				}
				if choice.Role == workspace.RoleDeny {
					why = ""
				}
				if (r.State == "accepted") != (why == "") || r.Reason != why {
					t.Errorf("%s, unseen %v, %s: %s %q, want %q", name, unseen, choice.ID, r.State, r.Reason, why)
				}
			}
		}
	}
}

// The place is part of the revision: an answer to the one before is refused.
func TestAnotherPlaceIsAnotherRevision(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	id := openRequest(t, f, "q")
	last := ""
	for i, change := range []func(*wire.ShellCall){
		func(*wire.ShellCall) {},
		func(c *wire.ShellCall) { c.Cwd = "/etc" },
		func(c *wire.ShellCall) { c.Cwd = "/etc"; c.Env = []wire.CallVar{{Name: "A", Value: "1"}} },
		func(c *wire.ShellCall) { c.Cwd = "/etc"; c.Env = []wire.CallVar{{Name: "A", Value: "2"}} },
		func(c *wire.ShellCall) { c.Cwd = "/etc"; c.Env = []wire.CallVar{{Name: "A", Value: "[redacted]"}} },
		func(c *wire.ShellCall) {
			c.Cwd = "/etc"
			c.Env, c.Odd = []wire.CallVar{{Name: "A", Value: "[redacted]"}}, true
		},
	} {
		f.read(t, 1, placeRequest(placeAction(change)))
		q := must[workspace.Item](t)(loadProjectedItem(s.read, ctx, kindRequest, id, 0, true, true)).(*workspace.Request)
		if q.Rev == last {
			t.Fatalf("change %d kept the revision", i)
		}
		if last != "" {
			r, err := s.Accept(ctx, "desk", "k"+q.Rev, Answer{ConversationID: "c1", Generation: "g1", RunID: q.RunID, RequestID: id, RequestRev: last, ChoiceID: "once"})
			if err != nil || r.State != "refused" || r.Reason != reasonConflict {
				t.Fatalf("change %d: an answer to the one before: %s %s %v", i, r.State, r.Reason, err)
			}
		}
		last = q.Rev
	}
}

// How much of a command is missing is said to be unknown only where that is
// understood. Any other stream finds the one byte it reads as a cut.
func TestAnUnknownCutIsNegotiated(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	id := openRequest(t, f, "q")
	a := workspace.Action{SubjectKind: "command", Kind: "command", Target: "shop", Command: "make one", Source: wire.SourceScreen, OmittedBytes: 1, OmittedUnknown: true}
	r := placeRequest(a)
	r.Requests[0].Choices = a.Offered(placeChoices) // as the reader does
	f.read(t, 1, r)
	for _, place := range []bool{true, false} {
		q := must[workspace.Item](t)(loadProjectedItem(s.read, ctx, kindRequest, id, 0, true, place)).(*workspace.Request)
		if q.Action.OmittedUnknown != place || q.Action.OmittedBytes != 1 || len(q.Choices) != 1 || q.Choices[0].ID != "reject" {
			t.Errorf("place %v: %+v, %+v", place, q.Action, q.Choices)
		}
	}
}

// A route's own picks and a place that is not sent narrow a request
// together. When they leave nothing, it is the terminal's and says why.
func TestPicksOfAnUnseenPlace(t *testing.T) {
	a := placeAction(func(c *wire.ShellCall) { c.Cwd = "/usr/local" })
	for name, tc := range map[string]struct {
		picks []string
		mode  string
		left  string
		why   string
	}{
		"both":      {[]string{"once", "reject"}, "live", "reject", ""},
		"no picks":  {nil, "live", "reject", ""},
		"no denial": {[]string{"once"}, "terminal", TerminalChoice.ID, inspection.NotShownPlace},
	} {
		s, _ := openTest(t)
		recovered(t, s)
		seedConversation(t, s, "c1")
		f := newFeed(s, "c1")
		id := openRequest(t, f, "q")
		r := placeRequest(a)
		r.Requests[0].Picks = tc.picks
		f.read(t, 1, r)
		q := must[workspace.Item](t)(loadProjectedItem(s.read, ctx, kindRequest, id, 0, true, false)).(*workspace.Request)
		if len(q.Choices) != 1 || q.Choices[0].ID != tc.left || q.ResponseMode != tc.mode || q.Unanswerable != tc.why {
			t.Errorf("%s: %+v", name, q)
		}
		all := must[workspace.Item](t)(loadProjectedItem(s.read, ctx, kindRequest, id, 0, true, true)).(*workspace.Request)
		if want := len(tc.picks); want != 0 && len(all.Choices) != want || want == 0 && len(all.Choices) != 2 {
			t.Errorf("%s: shown the place, offered %+v", name, all.Choices)
		}
	}
}
