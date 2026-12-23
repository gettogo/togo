package terminal

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/wire"
)

func permissionItem(i *wire.Inspection) harness.Item {
	return harness.Item{ID: "per_1", TurnID: "t", Kind: harness.KindQuestion, At: time.Unix(1, 0), Question: &harness.QuestionBody{
		Approve: "once", Deny: "reject", Inspection: i, Questions: []harness.Question{{ID: "0", Prompt: "Allow bash?", Options: []harness.Choice{
			{ID: "once", Label: "Allow once"}, {ID: "always", Label: "Always allow"}, {ID: "reject", Label: "Deny"}}}}}}
}

// The request itself offers only what may be answered, each choice named
// for what it does.
func TestAPermissionOffersOnlyWhatWasShown(t *testing.T) {
	command := func(change func(*wire.Inspection)) *wire.Inspection {
		i := &wire.Inspection{Kind: wire.SubjectCommand, Text: "cat list", Source: wire.SourceHook}
		change(i)
		return i
	}
	for name, tc := range map[string]struct {
		i     *wire.Inspection
		whole bool
	}{
		"whole":           {command(func(*wire.Inspection) {}), true},
		"missing":         {&wire.Inspection{Kind: wire.SubjectText, Text: "No request text supplied", Source: wire.SourceMissing}, false},
		"cut by one byte": {command(func(i *wire.Inspection) { i.OmittedBytes = 1 }), false},
		"partly hidden":   {command(func(i *wire.Inspection) { i.Text, i.Redacted = "TOKEN=[redacted] ./deploy", true }), true},
	} {
		r, ok := keysRequest("opencode", permissionItem(tc.i), "/w")
		u := r.updates[0]
		roles := ""
		for _, c := range u.Choices {
			roles += c.Role + " "
		}
		want := "deny "
		if tc.whole {
			want = "allow other deny "
		}
		if !ok || r.unanswerable != "" || u.ResponseMode != "live" || roles != want || u.Action.Redacted != tc.i.Redacted {
			t.Errorf("%s: roles %q, %+v, %q", name, roles, u, r.unanswerable)
		}
	}
	hidden := permissionItem(command(func(i *wire.Inspection) { i.Text, i.Redacted = "[redacted]", true }))
	if r, _ := keysRequest("opencode", hidden, "/w"); r.unanswerable == "" || r.updates[0].ResponseMode != terminalOnly {
		t.Errorf("offered %+v", r.updates[0])
	}
	// Several fields of a request cut short: no answer to them is only a deny.
	several := permissionItem(command(func(i *wire.Inspection) { i.OmittedBytes = 1 }))
	several.Question.Questions = append(several.Question.Questions, harness.Question{ID: "1", Prompt: "Which?", Options: []harness.Choice{{ID: "a", Label: "A"}}})
	c := newConv("c", "s", "", "feed")
	c.agent = "opencode"
	(&Terminal{opt: Options{Logf: t.Logf}}).keepOpen(c, &sessionState{}, engine.WaitingRequest{ID: several.ID, Item: several, FormAdapter: "opencode"})
	if u := c.reqs[several.ID].updates[0]; u.Form == nil || u.ResponseMode != terminalOnly || u.Unanswerable == "" {
		t.Errorf("a form cut short: %+v", u)
	}
	// With no deny to offer, the terminal takes it.
	it := permissionItem(&wire.Inspection{Kind: wire.SubjectText, Text: "-", Source: wire.SourceMissing})
	it.Question.Deny = ""
	if r, _ := keysRequest("opencode", it, "/w"); r.unanswerable == "" || r.updates[0].ResponseMode != terminalOnly {
		t.Errorf("offered %+v", r.updates[0])
	}
}

// Claude Code's plan arrives as a question. It says why it is not answered
// here before anyone tries.
func TestAClaudePlanSaysWhyBeforeAnAnswer(t *testing.T) {
	it := permissionItem(&wire.Inspection{Kind: wire.SubjectText, Text: "1. Test it.", Source: wire.SourceHook})
	r, ok := keysRequest("claude", it, "/w")
	if !ok || r.unanswerable != typedPlan || r.updates[0].ResponseMode != terminalOnly {
		t.Fatalf("%+v %q", r.updates, r.unanswerable)
	}
	c := newConv("c", "s", "", "feed")
	c.setRequest(r, it, t.Logf)
	if got := c.reqs["per_1"].updates[0].Unanswerable; got != typedPlan {
		t.Fatalf("the record says %q", got)
	}
}

// What an earlier helper recorded as the reason goes once the request can
// be answered: a restart must not leave it beside a live choice.
func TestAnOldReasonGoesOnceTheRequestCanBeAnswered(t *testing.T) {
	it := permissionItem(&wire.Inspection{Kind: wire.SubjectCommand, Text: "make", Source: wire.SourceHook})
	c := newConv("c", "s", "", "feed")
	c.agent = "opencode"
	r, _ := keysRequest(c.agent, it, "")
	c.setRequest(r, it, t.Logf)
	e := c.reqs[it.ID]
	e.open.Unanswerable, e.dirty, e.updates = typedUnread, false, nil // as read back from the store
	(&Terminal{opt: Options{Logf: t.Logf}}).keepOpen(c, &sessionState{}, engine.WaitingRequest{ID: it.ID, Item: it})
	if e := c.reqs[it.ID]; !e.dirty || e.updates[0].Unanswerable != "" {
		t.Fatalf("kept %+v", e.open)
	}
}
