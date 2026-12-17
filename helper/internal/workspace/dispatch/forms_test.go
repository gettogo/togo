package dispatch

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

func formRig(t *testing.T, adapter string) (*answerRig, store.Answer) {
	t.Helper()
	r := newAnswerRig(t, "live")
	q := &r.agent.q
	q.FormAdapter = adapter
	q.Fields = []harness.Question{{ID: "0", Prompt: q.Prompt, Options: q.Options, AllowText: true},
		{ID: "1", Prompt: "Which other checks?", Options: []harness.Choice{{ID: "lint", Label: "Lint", Detail: "Check the code"}, {ID: "race", Label: "Race"}}, AllowText: true, Multi: adapter != "codex"}}
	q.Count = len(q.Fields)
	r.roster.set(Binding{terminal.Binding{Incarnation: answerProcess, ConversationID: "chat", Generation: "g", SessionID: answerSession, Agent: adapter, Availability: "online", OpenRequests: []string{"q1"}}})
	u := store.RequestUpdate{Native: "q1", RunNative: "u1", Question: q.Prompt, Action: workspace.Action{Kind: "question", Target: "shop"},
		Choices: r.request.Choices, Form: terminal.QuestionForm(q.Fields), State: "open", ResponseMode: "live"}
	if err := r.db.RecordReading(t.Context(), store.Reading{ConversationID: "chat", Requests: []store.RequestUpdate{u}}); err != nil {
		t.Fatal(err)
	}
	ask := r.find(t, "q1")
	answers := []workspace.FieldAnswer{{QuestionID: "0", OptionIDs: []string{"once"}}, {QuestionID: "1", Text: " check "}}
	if q.Fields[1].Multi {
		answers[1].OptionIDs = []string{"lint", "race"}
	}
	return r, store.Answer{ConversationID: "chat", Generation: "g", RequestID: ask.ID, RequestRev: ask.Rev, RunID: ask.RunID, Answers: &answers}
}

func (r *answerRig) submit(t *testing.T, id string, in store.Answer) workspace.Receipt {
	t.Helper()
	receipt, err := r.svc.Command(t.Context(), "owner", id, in)
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

func TestOneCallForTheWholeForm(t *testing.T) {
	for _, adapter := range []string{"claude", "opencode", "codex"} {
		t.Run(adapter, func(t *testing.T) {
			r, in := formRig(t, adapter)
			if adapter == "claude" {
				r.agent.way = engine.AnswerByHook
				r.agent.result.Acknowledged = true
			}
			wantState(t, r.submit(t, "one", in), "accepted", "")
			state := "accepted"
			if adapter == "claude" {
				state = "applied"
			}
			wantState(t, r.receipt(t, "one"), state, "")
			wantState(t, r.submit(t, "one", in), state, "")
			want := `{"0":["once"],"1":["lint","race"," check "]}`
			if adapter == "codex" {
				want = `{"0":["once"],"1":[" check "]}`
			}
			if r.agent.sent() != 1 || r.agent.calls[0].Target != "q1" || string(r.agent.calls[0].Args["answers"]) != want || len(r.apr.answers) != 0 {
				t.Fatal("expected one complete ordered action and no approval")
			}
		})
	}
}

func TestFormRouteAndLaterQuestionsStayPinned(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*engine.Question)
	}{
		{"later detail", func(q *engine.Question) { q.Fields[1].Options[0].Detail = "Changed" }},
		{"hook gone", func(q *engine.Question) { q.FormAdapter = "" }},
		{"new route", func(q *engine.Question) { q.FormAdapter = "opencode" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, in := formRig(t, "claude")
			r.agent.way = engine.AnswerByHook
			r.svc.beforeCall = func() { tc.change(&r.agent.q) }
			wantState(t, r.submit(t, "one", in), "accepted", "")
			wantState(t, r.receipt(t, "one"), "withdrawn", requestChanged)
			if r.agent.sent() != 0 {
				t.Fatal("the changed ask got a call")
			}
		})
	}
}

func TestRefuseLossyOrStaleFormBeforeClaim(t *testing.T) {
	r, in := formRig(t, "claude")
	r.agent.way = engine.AnswerByHook
	(*in.Answers)[1].Text = "Lint"
	wantState(t, r.submit(t, "ambiguous", in), "refused", terminal.PickOption)
	(*in.Answers)[1].Text = "new"
	r.agent.q.Fields[1].Options[0].Detail = "Changed"
	wantState(t, r.submit(t, "stale", in), "refused", requestChanged)
	r.agent.way = engine.AnswerByKeys
	wantState(t, r.submit(t, "keys", in), "refused", answerTyped)
	if r.agent.sent() != 0 {
		t.Fatal("unexpected reply")
	}
}

func TestScalarReplyUsesOnlyTheTextChoice(t *testing.T) {
	r, in := formRig(t, "codex")
	q := &r.agent.q
	q.Count, q.Fields = 1, q.Fields[:1]
	u := store.RequestUpdate{Native: "q1", RunNative: "u1", Question: q.Prompt, Action: workspace.Action{Kind: "question", Target: "shop"}, Choices: r.request.Choices, State: "open", ResponseMode: "live"}
	if err := r.db.RecordReading(t.Context(), store.Reading{ConversationID: "chat", Requests: []store.RequestUpdate{u}}); err != nil {
		t.Fatal(err)
	}
	in.RequestRev = r.find(t, "q1").Rev
	in.Answers, in.ChoiceID, in.Text = nil, "once", " custom "
	wantState(t, r.submit(t, "mixed", in), "refused", "invalid_form")
	in.ChoiceID = "text"
	q.Fields[0].Default = []string{"once"}
	wantState(t, r.submit(t, "renewed", in), "refused", requestChanged)
	q.Fields[0].Default = nil
	wantState(t, r.submit(t, "text", in), "accepted", "")
	if r.agent.sent() != 1 || string(r.agent.calls[0].Args["answers"]) != `{"0":[" custom "]}` {
		t.Fatal("scalar reply changed")
	}
}

func TestCommaInClaudeReplyNeedsTheHooksAcknowledgment(t *testing.T) {
	for _, ack := range []bool{false, true} {
		r, in := formRig(t, "claude")
		r.agent.way = engine.AnswerByHook
		(*in.Answers)[1].Text = "yes, but only the tests"
		r.agent.result.Acknowledged = ack
		r.agent.act = func() {
			// Even an apparently exact match cannot prove how the hook joined it.
			if err := r.db.RecordReading(t.Context(), store.Reading{ConversationID: "chat", Requests: []store.RequestUpdate{
				{RunNative: "u1", Native: "q1", State: "answered", Decision: "answered", Answers: in.Answers},
			}}); err != nil {
				t.Fatal(err)
			}
			wantState(t, r.receipt(t, "comma"), "settled", "closed_unknown")

		}
		wantState(t, r.submit(t, "comma", in), "accepted", "")
		if r.agent.sent() != 1 || string(r.agent.calls[0].Args["answers"]) != `{"0":["once"],"1":["lint","race","yes, but only the tests"]}` {
			t.Fatal("the comma split the reply or prevented delivery")
		}

		if ack {
			wantState(t, r.receipt(t, "comma"), "applied", "")
		} else {
			wantState(t, r.receipt(t, "comma"), "settled", "closed_unknown")
		}
	}
}

func TestLegacyPickOverridesTheDefaultOnce(t *testing.T) {
	for _, tc := range []string{"explicit", "replaced"} {
		t.Run(tc, func(t *testing.T) {
			r, in := formRig(t, "opencode2")
			q := &r.agent.q
			q.Count, q.Fields = 1, q.Fields[:1]
			q.Fields[0].Default = []string{"once"}
			u := store.RequestUpdate{Native: "q1", RunNative: "u1", Question: q.Prompt,
				Action: workspace.Action{Kind: "question", Target: "shop"}, Choices: r.request.Choices,
				Form: terminal.QuestionForm(q.Fields), State: "open", ResponseMode: "live"}
			if err := r.db.RecordReading(t.Context(), store.Reading{ConversationID: "chat", Requests: []store.RequestUpdate{u}}); err != nil {
				t.Fatal(err)
			}
			in.RequestRev = r.find(t, "q1").Rev
			in.Legacy, in.Answers, in.ChoiceID = true, nil, "deny"
			if tc == "replaced" {
				r.svc.beforeCall = func() { q.Fields[0].Default = nil }
			}
			wantState(t, r.submit(t, "pick", in), "accepted", "")
			if tc == "replaced" {
				wantState(t, r.receipt(t, "pick"), "withdrawn", requestChanged)
				if r.agent.sent() != 0 {
					t.Fatal("the replacement received a choice for the old question")
				}
				return
			}
			wantState(t, r.submit(t, "pick", in), "accepted", "")
			if r.agent.sent() != 1 || string(r.agent.calls[0].Args["answers"]) != `{"0":["deny"]}` {
				t.Fatal("the explicit pick should reach the agent exactly once")
			}
		})
	}
}
