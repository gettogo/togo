package rpc

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	jsonrpc "github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

func checkProjectedForm(t *testing.T, items workspace.Items, forms bool) *workspace.Request {
	t.Helper()
	var question *workspace.Request
	var conv *workspace.Conversation
	for _, item := range items {
		switch v := item.(type) {
		case *workspace.Request:
			question = v
		case *workspace.Conversation:
			conv = v
		}
	}
	if question == nil || conv == nil || slices.Contains(conv.Actions, "answer") != forms {
		t.Fatal("lost ask or offered the wrong action")
	}
	if forms {
		if question.Form == nil || len(question.Form.Questions) != 2 || question.ResponseMode != "live" || question.Choices != nil {
			t.Fatal("missing whole live form")
		}
	} else if question.Form != nil || question.ResponseMode != "terminal" || len(question.Choices) != 1 {
		t.Fatal("old stream must only show the first field")
	}
	return question
}

func TestFormCommandsAndViewsAreNegotiatedPerConnection(t *testing.T) {
	f := newFixture(t)
	gen := f.conversation("c1")
	plain := f.open(1 << 20)
	enhanced := f.dial(true)
	enhanced.hello(true)
	var opened workspace.Opened
	enhanced.call("workspace.open", workspace.Open{Features: []string{"unknown", "forms.v1"}, MaxFrame: 1 << 20}).ok(t, &opened)
	if !slices.Equal(opened.Features, []string{"forms.v1"}) {
		t.Fatal(opened.Features)
	}
	_, before := plain.snapshot()
	plain.call("workspace.follow", workspace.Follow{After: before}).ok(t, nil)
	err := f.db.RecordReading(context.Background(), store.Reading{ConversationID: "c1",
		Runs: []store.RunUpdate{{Native: "r", Phase: "waiting", StartedAt: time.Now()}},
		Requests: []store.RequestUpdate{{Native: "q", RunNative: "r", State: "open", ResponseMode: "live",
			Question: "Where?", Action: workspace.Action{Kind: "question", Target: "app"},
			Choices: []workspace.Choice{{ID: "here", Label: "Here"}},
			Form: &workspace.Form{Questions: []harness.Question{
				{ID: "where", Prompt: "Where?", Options: []harness.Choice{{ID: "here", Label: "Here"}}},
				{ID: "name", Prompt: "Name?", AllowText: true},
			}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	enhanced.call("workspace.follow", workspace.Follow{After: before}).ok(t, nil)
	var q *workspace.Request
	for _, c := range []*client{plain, enhanced} {
		var event workspace.Event
		if err := json.Unmarshal(c.event(), &event); err != nil {
			t.Fatal(err)
		}
		items, after := c.snapshot()
		current := checkProjectedForm(t, items, c == enhanced)
		change := checkProjectedForm(t, event.Put, c == enhanced)
		if event.Previous != before || event.Cursor != after || current.Identity != change.Identity || q != nil && current.Identity != q.Identity {
			t.Fatal("projections diverged")
		}
		q = current
	}
	cmd := workspace.Command{CommandID: "form", Op: "answer", ConversationID: "c1", Generation: gen, RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev, Answers: &[]workspace.FieldAnswer{
		{QuestionID: "where", OptionIDs: []string{"here"}}, {QuestionID: "name", Text: "Desk "},
	}}
	if r := plain.call("workspace.command", cmd); r.Error == nil || r.Error.Code != jsonrpc.CodeInvalidParams {
		t.Fatal("unnegotiated command reached admission")
	}
	scalar := cmd
	scalar.Answers = nil
	scalar.ChoiceID = "here"
	for _, tc := range []struct {
		c      *client
		reason string
	}{{plain, "terminal_only"}, {enhanced, "invalid_form"}} {
		scalar.CommandID = tc.reason
		var receipt workspace.Receipt
		tc.c.call("workspace.command", scalar).ok(t, &receipt)
		if receipt.Reason != tc.reason {
			t.Errorf("scalar got %s, want %s", receipt.Reason, tc.reason)
		}
	}
	var receipt workspace.Receipt
	enhanced.call("workspace.command", cmd).ok(t, &receipt)
	if receipt.State != "accepted" || receipt.ID != "form" {
		t.Fatalf("form %s/%s", receipt.State, receipt.Reason)
	}
	var saved workspace.Receipt
	plain.call("workspace.read", workspace.Read{View: "receipt", CommandID: "form"}).ok(t, &saved)
	if saved != receipt {
		t.Fatal("legacy stream lost the receipt")
	}
}
