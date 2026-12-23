package store

import (
	"slices"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

type permission struct {
	action workspace.Action
	whole  bool
}

// permissions are a permission's targets as the helper records them, and
// whether a person was shown enough of each to agree to it.
func permissions() map[string]permission {
	command := func(change func(*workspace.Action)) workspace.Action {
		a := workspace.Action{Kind: "question", SubjectKind: wire.SubjectCommand, Target: "shop", Command: "cat list", Source: wire.SourceHook}
		change(&a)
		return a
	}
	return map[string]permission{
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
				if want := tc.whole || c.Role == workspace.RoleDeny && !tc.action.Hidden(); (r.State == "accepted") != want {
					t.Fatalf("%s/%s", r.State, r.Reason)
				} else if !want && !strings.Contains(r.Reason, "terminal") {
					t.Fatalf("refused without saying why: %q", r.Reason)
				}
			})
		}
	}
}

// An answer in doubt stays the only one its request takes when a newer
// helper reads the same ask again and says more of its choices, or offers
// fewer of them: nothing was asked anew.
func TestSayingMoreOfAChoiceReleasesNoAnswer(t *testing.T) {
	old := []workspace.Choice{{ID: "once", Label: "Allow once"}, {ID: "always", Label: "Always allow"}, {ID: "reject", Label: "Deny"}}
	now := []workspace.Choice{{ID: "once", Label: "Allow once", Role: workspace.RoleAllow}, {ID: "always", Label: "Always allow", Role: workspace.RoleOther, Detail: "Future requests too."},
		{ID: "reject", Label: "Deny", Role: workspace.RoleDeny}}
	relabelled := slices.Clone(now)
	relabelled[0].Label = "Allow everything"
	for name, tc := range map[string]struct {
		action string
		read   []workspace.Choice
		kept   bool
	}{
		"roles and a detail":         {"whole", now, true},
		"nothing left to choose":     {"missing", []workspace.Choice{TerminalChoice}, true},
		"only the deny left":         {"missing", now[2:], true},
		"another label":              {"whole", relabelled, false},
		"a choice gone from a whole": {"whole", now[1:], false},
	} {
		for _, restarted := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				s, _ := openTest(t)
				recovered(t, s)
				seedConversation(t, s, "c1")
				f := newFeed(s, "c1")
				id := openRequest(t, f, "q")
				u := RequestUpdate{RunNative: "u1", Native: "q", Question: "Allow?", Action: permissions()["whole"].action, Choices: old, ResponseMode: "live", State: "open"}
				f.read(t, 1, Reading{Requests: []RequestUpdate{u}})
				if r := answer(t, s, "k", id, "once"); r.State != "accepted" || !claim(t, s, effectOf(t, s, "k"), f, "k").Claimed {
					t.Fatalf("%+v", r)
				}
				if tc.action != "whole" {
					// Recorded by a helper that still took any choice for it.
					u.Action = permissions()[tc.action].action
					raw := must[string](t)(encodeJSON(u.Action))
					if _, err := s.db.Exec(`UPDATE request SET action = ? WHERE id = ?`, raw, id); err != nil {
						t.Fatal(err)
					}
				}
				if restarted {
					s = reopen(t, s)
					recovered(t, s)
					f.s = s
				}
				before := effectState(t, s, "k")
				u.Choices = tc.read
				f.read(t, 1, Reading{Requests: []RequestUpdate{u}})
				state, _ := requestState(t, s, id)
				again := answer(t, s, "k2", id, "reject")
				if tc.kept && (effectState(t, s, "k") != before || state == "open" || again.State != "refused") || !tc.kept && (state != "open" || again.State != "accepted") {
					t.Fatalf("request %s, effect %s, was %s; a second answer %s/%s", state, effectState(t, s, "k"), before, again.State, again.Reason)
				}
				if tc.kept {
					q := must[workspace.Item](t)(loadProjectedItem(s.read, ctx, kindRequest, id, 0, true, true)).(*workspace.Request)
					want := tc.read
					if want[0] == TerminalChoice {
						want = old // kept, to compare with what is offered next
					}
					if !slices.Equal(q.Choices, want) {
						t.Fatalf("the record still says %+v", q.Choices)
					}
				}
			})
		}
	}
}

// A choice someone picked keeps its meaning: a claim follows its request
// through a moment in the terminal, but never to another wording.
func TestAClaimNeverFollowsAChoiceToAnotherWording(t *testing.T) {
	deny := []workspace.Choice{{ID: "reject", Label: "Deny", Role: workspace.RoleDeny}}
	reworded := []workspace.Choice{{ID: "reject", Label: "Deny and stop the agent", Role: workspace.RoleDeny}}
	nothing := []workspace.Choice{TerminalChoice}
	type reading struct {
		choices []workspace.Choice
		why     string
	}
	held := "Answer it in the terminal."
	for name, tc := range map[string]struct {
		readings []reading
		kept     bool
	}{
		"held and offered again":                 {[]reading{{deny, held}, {deny, ""}}, true},
		"nothing left, then offered again":       {[]reading{{nothing, held}, {nothing, held}, {deny, ""}}, true},
		"reworded while held":                    {[]reading{{reworded, held}, {reworded, ""}}, false},
		"reworded after nothing was left":        {[]reading{{nothing, held}, {reworded, ""}}, false},
		"reworded, held and offered as it was":   {[]reading{{reworded, held}, {deny, ""}}, false},
		"reworded without leaving the workspace": {[]reading{{reworded, ""}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := openTest(t)
			recovered(t, s)
			seedConversation(t, s, "c1")
			f := newFeed(s, "c1")
			id := openRequest(t, f, "q")
			read := func(r reading) {
				t.Helper()
				f.read(t, 1, Reading{Requests: []RequestUpdate{{RunNative: "u1", Native: "q", Question: "Allow?", Action: permissions()["cut by one byte"].action,
					Choices: r.choices, ResponseMode: "live", State: "open", Unanswerable: r.why}}})
			}
			read(reading{deny, ""})
			if r := answer(t, s, "k", id, "reject"); r.State != "accepted" || !claim(t, s, effectOf(t, s, "k"), f, "k").Claimed {
				t.Fatalf("%+v", r)
			}
			for _, r := range tc.readings {
				read(r)
			}
			var stale int
			if err := s.read.QueryRow(`SELECT stale FROM effect WHERE id = ?`, effectOf(t, s, "k")).Scan(&stale); err != nil {
				t.Fatal(err)
			}
			state, command := requestState(t, s, id)
			receipt, _ := receipt(t, s, "k")
			if tc.kept && (stale != 0 || state != "claimed" || command != "k" || receipt != "accepted") ||
				!tc.kept && (stale != 1 || state != "open" || receipt != "uncertain") {
				t.Fatalf("request %s of %q, stale %d, receipt %s", state, command, stale, receipt)
			}
			if last := tc.readings[len(tc.readings)-1].choices; requestRecord(t, s, id).Choices[0].Label != last[0].Label {
				t.Fatalf("the record offers %+v", requestRecord(t, s, id).Choices)
			}
		})
	}
}

// A request that outlives its run keeps the reason it is the terminal's.
func TestAMovedRequestKeepsItsReason(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	id := openRequest(t, f, "q")
	u := RequestUpdate{RunNative: "u1", Native: "q", Question: "Allow?", Action: permissions()["only a marker"].action,
		Choices: []workspace.Choice{TerminalChoice}, ResponseMode: "live", State: "open", Unanswerable: "It holds a secret. Answer it in the terminal."}
	f.read(t, 1, Reading{Requests: []RequestUpdate{u}})
	why := u.Unanswerable
	u.RunNative, u.MovedFrom = "q-run", "u1"
	for _, given := range []string{why, ""} {
		u.Unanswerable = given
		f.read(t, 1, Reading{Runs: []RunUpdate{{Native: "q-run", Phase: "waiting", StartedAt: time2}, {Native: "u1", Phase: "completed", StartedAt: time1, EndedAt: time2}}, Requests: []RequestUpdate{u}})
		q := must[workspace.Item](t)(loadProjectedItem(s.read, ctx, kindRequest, id, 0, true, true)).(*workspace.Request)
		if q.State != "open" || q.ResponseMode != "terminal" || q.Unanswerable == "" || given != "" && q.Unanswerable != why {
			t.Fatalf("moved: %s %s %q", q.State, q.ResponseMode, q.Unanswerable)
		}
	}
}

// No form is exempt: every submission of one not shown whole is refused,
// so it is never live, and it says why.
func TestAFormNotShownWholeIsNeverLive(t *testing.T) {
	for name, tc := range permissions() {
		f, ask, in := newForm(t)
		ask.Action = tc.action
		if ask.Action.Command != "" {
			ask.Action.SubjectKind, ask.Action.Target, ask.Action.Command = wire.SubjectText, ask.Action.Command, ""
		}
		f.read(t, 1, Reading{Requests: []RequestUpdate{ask}})
		q := must[workspace.Item](t)(loadProjectedItem(f.s.read, ctx, kindRequest, in.RequestID, 0, true, true)).(*workspace.Request)
		in.RequestRev = q.Rev
		r := must[Receipt](t)(f.s.Accept(ctx, "phone", "k", in))
		if (q.ResponseMode == "live") != tc.whole || (r.State == "accepted") != tc.whole || (q.Unanswerable == "") != tc.whole {
			t.Errorf("%s: %s %q, answer %s/%s", name, q.ResponseMode, q.Unanswerable, r.State, r.Reason)
		}
	}
}

// The older reader's view of an optional field shows its picks in place of
// the form: without what it does not know, as every other choice.
func TestAnOlderReadersPicksHaveNoNewFields(t *testing.T) {
	f, ask, in, _ := onePickForm(t, true, false, false)
	for i := range ask.Choices {
		ask.Choices[i].Role, ask.Choices[i].Detail = workspace.RoleOther, "More."
	}
	f.read(t, 1, Reading{Requests: []RequestUpdate{ask}})
	q := must[workspace.Item](t)(loadProjectedItem(f.s.read, ctx, kindRequest, in.RequestID, 0, false, true)).(*workspace.Request)
	if q.ResponseMode != "live" || len(q.Choices) != 2 {
		t.Fatalf("%+v", q)
	}
	for _, c := range q.Choices {
		if c.Role != "" || c.Detail != "" {
			t.Fatalf("an older reader got %+v", c)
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
		Choices: []workspace.Choice{{ID: "keep", Label: "No", Role: workspace.RoleDeny, Detail: "Nothing runs."}}, Unanswerable: "Answer it in the terminal."}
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
	if q := read(false); q.Unanswerable != "" || q.Choices[0].Role != "" || q.Choices[0].Detail != "" {
		t.Fatalf("an older reader got %+v", q)
	}
	q := read(true)
	if q.Unanswerable != u.Unanswerable || q.Choices[0].Role != workspace.RoleDeny || q.Choices[0].Detail == "" {
		t.Fatalf("got %+v", q)
	}
	// Only the reason changes: a new revision of the same request.
	u.Unanswerable = "Answer it there."
	f.read(t, 1, Reading{Requests: []RequestUpdate{u}})
	if next := read(true); next.Unanswerable != u.Unanswerable || next.Rev == q.Rev {
		t.Fatalf("got %+v", next)
	}
}

// A live request always takes at least one choice it lists. One that takes
// none, for whatever reason, is the terminal's, also for a moment only.
func TestALiveRequestTakesAChoiceItLists(t *testing.T) {
	deny := workspace.Choice{ID: "reject", Label: "Deny", Role: workspace.RoleDeny}
	allow := workspace.Choice{ID: "once", Label: "Allow once", Role: workspace.RoleAllow}
	for name, tc := range permissions() {
		for _, why := range []string{"", "Answer it in the terminal."} {
			for _, choices := range [][]workspace.Choice{{allow}, {allow, deny}, {deny}} {
				s, _ := openTest(t)
				recovered(t, s)
				seedConversation(t, s, "c1")
				f := newFeed(s, "c1")
				id := openRequest(t, f, "q")
				u := RequestUpdate{RunNative: "u1", Native: "q", Question: "Allow?", Action: tc.action, Choices: choices, ResponseMode: "live", State: "open", Unanswerable: why}
				f.read(t, 1, Reading{Requests: []RequestUpdate{u}})
				q := must[workspace.Item](t)(loadProjectedItem(s.read, ctx, kindRequest, id, 0, true, true)).(*workspace.Request)
				taken := 0
				for _, c := range q.Choices {
					row := must[requestRow](t)(scanRequest(s.read.QueryRow(`SELECT `+requestCols+` FROM request WHERE id = ?`, id)))
					if row.Mode == "live" && row.mayAnswer(Answer{ChoiceID: c.ID}) {
						taken++
					}
				}
				if want := why == "" && (tc.whole || !tc.action.Hidden() && choices[len(choices)-1].ID == "reject"); (q.ResponseMode == "live") != want || (taken > 0) != want || want && q.Unanswerable != "" {
					t.Fatalf("%s, %q, %d choices: %s, %d taken, %q", name, why, len(choices), q.ResponseMode, taken, q.Unanswerable)
				}
				if why != "" {
					// It can be answered after all: live again, without a reason.
					u.Unanswerable = ""
					f.read(t, 1, Reading{Requests: []RequestUpdate{u}})
					q = must[workspace.Item](t)(loadProjectedItem(s.read, ctx, kindRequest, id, 0, true, true)).(*workspace.Request)
					if (q.Unanswerable == "") != (q.ResponseMode == "live") || (q.ResponseMode == "live") != (tc.whole || !tc.action.Hidden() && choices[len(choices)-1].ID == "reject") {
						t.Fatalf("%s: %s %q", name, q.ResponseMode, q.Unanswerable)
					}
				}
			}
		}
	}
}

// An answer on its way keeps its claim when the request stops being
// offered, whichever kind it is: nothing asked anew.
func TestAClaimSurvivesTheOfferEnding(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	id := openRequest(t, f, "q")
	if r := answer(t, s, "k", id, "once"); r.State != "accepted" {
		t.Fatalf("%+v", r)
	}
	if res := claim(t, s, effectOf(t, s, "k"), f, "k"); !res.Claimed {
		t.Fatalf("%+v", res)
	}
	f.read(t, 1, Reading{Requests: []RequestUpdate{{RunNative: "u1", Native: "q", Question: "Run the tests?", ResponseMode: "live", State: "open",
		Action: actionFor(), Choices: choicesFor(), Unanswerable: "Answer it in the terminal."}}})
	if state, _ := receipt(t, s, "k"); state != "accepted" || effectState(t, s, "k") != "claimed" {
		t.Fatalf("receipt %s, effect %s", state, effectState(t, s, "k"))
	}
}

// A question keeps what was asked beside the choices its route takes. Only
// those are offered and accepted while it is open; a claim in doubt from
// before the record said so stays; and one answered in words at the desk
// closes as it was.
func TestOnlyTheRoutesChoicesAreOffered(t *testing.T) {
	yes := true
	f, ask, in, _ := onePickForm(t, true, true, true)
	pick := pickAsForm(in, workspace.FieldAnswer{QuestionID: "where", OptionIDs: []string{"local"}})
	pick.RequestRev = requestRecord(t, f.s, in.RequestID).Rev
	if r := must[Receipt](t)(f.s.Accept(ctx, "phone", "k", pick)); r.State != "accepted" || !claim(t, f.s, effectOf(t, f.s, "k"), f, "k").Claimed {
		t.Fatalf("%+v", r)
	}
	ask.Picks = []string{"local"}
	f.read(t, 1, Reading{Requests: []RequestUpdate{ask}})
	if state, command := requestState(t, f.s, in.RequestID); state != "claimed" || command != "k" {
		t.Fatalf("the claim became %s of %q", state, command)
	}

	f, ask, in, _ = onePickForm(t, true, true, true)
	ask.Picks = []string{"local"}
	f.read(t, 1, Reading{Requests: []RequestUpdate{ask}})
	view := func(forms bool) *workspace.Request {
		return must[workspace.Item](t)(loadProjectedItem(f.s.read, ctx, kindRequest, in.RequestID, 0, forms, true)).(*workspace.Request)
	}
	q := view(true).Form.Questions[0]
	if q.AllowText || !*q.Required || q.Default != nil || len(q.Options) != 1 || q.Options[0].ID != "local" {
		t.Fatalf("offered %+v", q)
	}
	if old := view(false); len(old.Choices) != 1 || old.Choices[0].ID != "local" || old.ResponseMode != "live" {
		t.Fatalf("offered an older reader %+v", old)
	}
	rev := view(true).Rev
	for id, a := range map[string][]workspace.FieldAnswer{"blank": {}, "words": {{QuestionID: "where", Text: "x"}}, "other": {{QuestionID: "where", OptionIDs: []string{"remote"}}}} {
		bad := pickAsForm(in, a...)
		bad.RequestRev = rev
		if r := must[Receipt](t)(f.s.Accept(ctx, "phone", id, bad)); r.State != "refused" || r.Reason != PickOne {
			t.Fatalf("%s: %+v", id, r)
		}
	}
	good := pickAsForm(in, workspace.FieldAnswer{QuestionID: "where", OptionIDs: []string{"local"}})
	good.RequestRev = rev
	if r := must[Receipt](t)(f.s.Accept(ctx, "phone", "good", good)); r.State != "accepted" {
		t.Fatalf("%+v", r)
	}

	// A plain question answered in words: its outcome names a choice the
	// closed record still has.
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	g := newFeed(s, "c1")
	id := openRequest(t, g, "q")
	u := RequestUpdate{RunNative: "u1", Native: "q", Question: "Which?", Action: workspace.Action{Kind: "question", Target: "shop"}, ResponseMode: "live", State: "open", Picks: []string{"a"},
		Choices: []workspace.Choice{{ID: "a", Label: "A"}, {ID: "text", Label: "Reply", AcceptsText: &yes}}}
	g.read(t, 1, Reading{Requests: []RequestUpdate{u}})
	if got := requestRecord(t, s, id).Choices; len(got) != 1 || got[0].ID != "a" {
		t.Fatalf("offered %+v", got)
	}
	u.State, u.Decision, u.ChoiceID = "answered", "answered", "text"
	g.read(t, 1, Reading{Requests: []RequestUpdate{u}})
	if got := requestRecord(t, s, id); len(got.Choices) != 2 || got.Outcome == nil || got.Outcome.ChoiceID != "text" {
		t.Fatalf("closed %+v", got)
	}
}
