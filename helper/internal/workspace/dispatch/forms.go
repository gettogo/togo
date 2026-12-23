package dispatch

import (
	"cmp"
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// shownQuestion reports whether question item q asks what request asked
// showed the person: its prompt, and its choices with their labels and what
// the agent says of each.
func shownQuestion(q engine.Question, asked store.OpenRequest) bool {
	if q.Inspection != nil || asked.Action.SubjectKind != "" {
		action := terminal.QuestionAction(q.Inspection, "")
		if action.SubjectKind == wire.SubjectCommand {
			action.Target = asked.Action.Target
		}
		if action != asked.Action {
			return false
		}
	}
	if asked.Form != nil {
		return q.Answerable && reflect.DeepEqual(terminal.QuestionForm(q.Fields), asked.Form)
	}
	// A scalar can gain a condition or a default while the store is
	// catching up. Its choices alone no longer identify the ask.
	if q.Fields != nil && terminal.NeedsForm(terminal.QuestionForm(q.Fields)) {
		return false
	}
	var want []workspace.Choice
	for _, o := range q.Options {
		want = append(want, workspace.Choice{ID: o.ID, Label: cmp.Or(o.Label, o.ID), Detail: o.Detail})
	}
	return q.Count == 1 && !q.Multi && q.Answerable && q.Prompt == asked.Question &&
		sameChoices(want, q.AllowText || len(q.Options) == 0, asked)
}

// shownApproval is shownQuestion for an approval the approval store holds.
func shownApproval(a wire.Approval, asked store.OpenRequest) bool {
	question := a.Title
	if a.Detail != nil && *a.Detail != "" {
		question += "\n" + *a.Detail
	}
	if a.Change != "" {
		// A file's change, as its request shows it (terminal.askedBy).
		question = a.Title + "\n\n" + a.Change
	}
	var want []workspace.Choice
	for _, o := range a.Options {
		want = append(want, workspace.Choice{ID: strconv.Itoa(o.N), Label: o.Label})
	}
	return cmp.Or(question, "Approval") == asked.Question && sameChoices(want, a.AllowText, asked)
}

// sameChoices compares offered choices, and whether a typed reply is one,
// with the request's. A request not shown whole was recorded with its deny
// alone, so only that is compared.
func sameChoices(want []workspace.Choice, text bool, o store.OpenRequest) bool {
	asked := o.Choices
	if !o.Action.Whole() {
		asked, text = o.Action.Offered(asked), false
		want = slices.DeleteFunc(want, func(w workspace.Choice) bool {
			return !slices.ContainsFunc(asked, func(c workspace.Choice) bool { return c.ID == w.ID })
		})
	}
	var got []workspace.Choice
	typed := false
	for _, c := range asked {
		if c.AcceptsText != nil && *c.AcceptsText {
			typed = true
			continue
		}
		got = append(got, workspace.Choice{ID: c.ID, Label: c.Label, Detail: c.Detail})
	}
	return typed == text && slices.Equal(want, got)
}

// A question answered in words uses the same live route as a form.
// Check representability before taking the claim. Build the final call
// only from the frozen input returned to the winner of admission.
func (t *target) pinForm(q engine.Question, in store.Answer) string {
	if t.asked.Form == nil && in.Text == "" {
		return ""
	}
	if q.FormAdapter == "" || t.asked.Action.Kind != "question" || !answerServed(t.agent, q.FormAdapter) {
		return "terminal_only"
	}
	t.adapter = q.FormAdapter
	t.form = terminal.QuestionForm(q.Fields)
	t.legacyPick = in.Legacy && t.asked.Form != nil && t.form.AllowsLegacyPick()
	reply := t.values(in.ChoiceID, in.Text, in.Answers)
	t.hookProofOnly = reply.HookProofOnly
	return reply.Refuse
}

func (t target) values(choice, text string, answers *[]workspace.FieldAnswer) terminal.FormReply {
	if t.legacyPick && answers == nil && choice != "" && text == "" {
		// Preserve the scalar intent, receipt and resolution. The
		// agent alone needs the field id as well as the selected option.
		return terminal.FormValues(t.adapter, t.form, []workspace.FieldAnswer{{QuestionID: t.first, OptionIDs: []string{choice}}})
	}
	if t.asked.Form != nil {
		if answers == nil || choice != "" || text != "" {
			return terminal.FormReply{Refuse: "invalid_form"}
		}
		return terminal.FormValues(t.adapter, t.form, *answers)
	}
	if answers != nil {
		return terminal.FormReply{Refuse: "invalid_form"}
	}
	if text != "" {
		return terminal.FormValues(t.adapter, t.form, []workspace.FieldAnswer{{QuestionID: t.first, Text: text}})
	}
	return terminal.FormReply{Values: map[string][]string{t.first: {choice}}}
}

// send gives the answer the way version 1 does and says what came of it.
func send(ctx context.Context, t target, w store.Work, apr Approvals, eng Answerer) (store.AnswerOutcome, string) {
	if t.typed {
		return sendTyped(ctx, t, w, apr)
	}
	if t.approval {
		taken, err := apr.AnswerTaken(ctx, t.native, "option:"+w.ChoiceID, wire.ByPhone)
		switch {
		case err == nil && taken:
			return store.AnswerAcknowledged, ""
		case err == nil:
			// The asker did not take the reply in time; it is left for it
			// and may still be taken, so it cannot be told whether it went.
			return store.AnswerAmbiguous, ""
		}
		return failed(err)
	}
	reply := t.values(w.ChoiceID, w.Text, w.Answers)
	if reply.Refuse != "" || reply.HookProofOnly != t.hookProofOnly {
		return store.AnswerNotSent, requestChanged
	}
	answers, err := json.Marshal(reply.Values)
	if err != nil {
		return store.AnswerNotSent, ""
	}
	if t.keys {
		picked := reply.Values[t.field.ID]
		if len(picked) != 1 {
			return store.AnswerNotSent, requestChanged
		}
		return sendKeys(ctx, t, answers, picked[0], eng)
	}
	res, err := eng.Act(engine.WithQuestion(engine.WithoutKeys(ctx), t.print), harness.ActionRequest{Session: t.session, Action: harness.ActionAnswer,
		Target: t.native, Args: map[string]json.RawMessage{"answers": answers}})
	if err != nil {
		return failed(err)
	}
	switch res.Result {
	case harness.ResultApplied:
		if res.Acknowledged || t.affirms {
			return store.AnswerAcknowledged, ""
		}
		return store.AnswerSent, ""
	case harness.ResultFallback:
		return store.AnswerNotSent, ""
	}
	switch res.Reason {
	case harness.ReasonAnswered:
		return store.AnswerElsewhere, ""
	case harness.ReasonClosed:
		return store.AnswerNotSent, requestClosed
	case harness.ReasonUntied:
		return store.AnswerNotSent, answerUntied
	case harness.ReasonChanged:
		return store.AnswerNotSent, requestChanged
	}
	// A server that refused, or a call that timed out: it cannot be told.
	return store.AnswerAmbiguous, ""
}
