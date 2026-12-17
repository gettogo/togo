package store

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

const typedValue = "keep-out-of-storage-73b4 "

func newForm(t *testing.T) (*feed, RequestUpdate, Answer) {
	t.Helper()
	s, _ := openTest(t)
	recovered(t, s)
	f, ask := projectionFeed(t, s)
	open := must[[]OpenRequest](t)(s.OpenRequests(ctx, "session"))
	q := requestRecord(t, s, open[0].ID)
	return f, ask, Answer{ConversationID: q.ConversationID, Generation: q.Generation, RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev,
		Answers: &[]workspace.FieldAnswer{{QuestionID: "where", OptionIDs: []string{"local"}}, {QuestionID: "name", Text: typedValue}}}
}

func submitForm(t *testing.T, f *feed, in Answer, send bool) Work {
	t.Helper()
	r, w, err := f.s.Admit(ctx, "phone", "submit", in, Admission{})
	if err != nil || r.State != "accepted" || w.EffectID == "" || w.Kind != "answer" || !reflect.DeepEqual(w.Answers, in.Answers) {
		t.Fatalf("admit: %s/%s, %v", r.State, r.Reason, err)
	}
	if send && !claim(t, f.s, w.EffectID, f, "submit").Claimed {
		t.Fatal("claim failed")
	}
	return w
}

func TestFormSubmissionFreezesOneAnswerAndOnlyTheWinnerGetsIt(t *testing.T) {
	f, _, in := newForm(t)
	s := f.s
	copy := in.frozen()
	w := submitForm(t, f, in, false)
	(*in.Answers)[0].OptionIDs[0] = "elsewhere"
	(*in.Answers)[1].Text = "changed"
	if !reflect.DeepEqual(w.Answers, copy.Answers) {
		t.Fatal("work shares input storage")
	}
	if _, err := s.Accept(ctx, "phone", "submit", in); !errors.Is(err, ErrCommandReused) {
		t.Fatal("changed input reused command")
	}
	in = copy.frozen()
	(*in.Answers)[1].Text = typedValue[:len(typedValue)-1]
	if _, err := s.Accept(ctx, "phone", "submit", in); !errors.Is(err, ErrCommandReused) {
		t.Fatal("lost trailing space")
	}
	r, other, err := s.Admit(ctx, "desk", "second", copy, Admission{})
	if err != nil || r.Reason != "already_claimed" || other.EffectID != "" || other.Answers != nil {
		t.Fatalf("second answer %s %v", r.Reason, err)
	}
	if !claim(t, s, w.EffectID, f, "submit").Claimed {
		t.Fatal("claim failed")
	}
	if err := s.RecordAnswer(ctx, w.EffectID, AnswerAcknowledged, ""); err != nil {
		t.Fatal(err)
	}
	r, replay, err := s.Admit(ctx, "phone", "submit", copy, Admission{})
	if err != nil || r.State != "applied" || replay.Answers != nil || replay.EffectID != "" {
		t.Fatal("replayed work or lost receipt")
	}
	wantOutcome(t, s, in.RequestID, &workspace.Outcome{Decision: "answered"})
	var n int
	if err := s.read.QueryRow("SELECT count(*) FROM effect").Scan(&n); err != nil || n != 1 {
		t.Fatal("expected exactly one effect")
	}
}

func TestFormRefusalHasNoPartialEffect(t *testing.T) {
	f, _, in := newForm(t)
	s := f.s
	for _, tc := range []struct {
		id     string
		fields []workspace.FieldAnswer
	}{
		{"empty", []workspace.FieldAnswer{}},
		{"missing", (*in.Answers)[:1]},
		{"twice", []workspace.FieldAnswer{(*in.Answers)[0], (*in.Answers)[0]}},
		{"reversed", []workspace.FieldAnswer{(*in.Answers)[1], (*in.Answers)[0]}},
	} {
		bad := in
		bad.Answers = &tc.fields
		r, w, err := s.Admit(ctx, "phone", tc.id, bad, Admission{})
		if err != nil || r.State != "refused" || r.Reason != "invalid_form" || w.EffectID != "" || w.Answers != nil {
			t.Errorf("%s: %s/%s %v", tc.id, r.State, r.Reason, err)
		}
	}
	scalar := in
	scalar.Answers = nil
	scalar.ChoiceID = "local"
	if r := must[Receipt](t)(s.Accept(ctx, "phone", "scalar", scalar)); r.Reason != "invalid_form" {
		t.Fatal(r.Reason)
	}
	scalar.Legacy = true
	if r := must[Receipt](t)(s.Accept(ctx, "phone", "old", scalar)); r.Reason != "terminal_only" {
		t.Fatal(r.Reason)
	}
	if got := requestRecord(t, s, in.RequestID); got.State != "open" || got.Rev != in.RequestRev {
		t.Fatal("partial claim")
	}
	submitForm(t, f, in, true)
}

func TestFormMayExplicitlyOmitAllOptionalFields(t *testing.T) {
	f, ask, in := newForm(t)
	required := false
	for i := range ask.Form.Questions {
		ask.Form.Questions[i].Required = &required
	}
	f.read(t, 1, Reading{Requests: []RequestUpdate{ask}})
	in.RequestRev = requestRecord(t, f.s, in.RequestID).Rev
	in.Answers = &[]workspace.FieldAnswer{}
	submitForm(t, f, in, true)
	f.read(t, 1, Reading{Requests: []RequestUpdate{{RunNative: "u1", Native: "q1", State: "answered", Answers: in.Answers}}})
	wantReceipt(t, f.s, "submit", "settled", "closed_as_sent")
}

func TestFormLaterFieldChangeInvalidatesTheWholeAnswer(t *testing.T) {
	for _, send := range []bool{false, true} {
		f, ask, in := newForm(t)
		s := f.s
		w := submitForm(t, f, in, send)
		ask.Form.Questions[1].Header = "Use a public name"
		f.read(t, 1, Reading{Requests: []RequestUpdate{ask}})
		q := requestRecord(t, s, in.RequestID)
		if q.State != "open" || q.Rev == in.RequestRev {
			t.Fatal("renewal lost")
		}
		if send {
			if err := s.RecordAnswer(ctx, w.EffectID, AnswerAcknowledged, ""); err != nil {
				t.Fatal(err)
			}
			wantReceipt(t, s, "submit", "uncertain", "delivery_unknown")
		} else {
			if claim(t, s, w.EffectID, f, "late").Claimed {
				t.Fatal("stale delivery")
			}
			wantReceipt(t, s, "submit", "withdrawn", "request_changed")
		}
		r := must[Receipt](t)(s.Accept(ctx, "phone", "stale", in))
		if r.Reason != "conflict" || r.CurrentRev != q.Rev {
			t.Fatalf("stale claim: %+v", r)
		}
		before := must[string](t)(s.Head(ctx))
		ask.ResponseMode = "terminal"
		f.read(t, 1, Reading{Requests: []RequestUpdate{ask}})
		event := must[*Event](t)(s.Follow(ctx, FollowRequest{Forms: true, After: before}))
		if !slices.ContainsFunc(event.Put, func(item workspace.Item) bool {
			c, ok := item.(*workspace.Conversation)
			return ok && !slices.Contains(c.Actions, "answer")
		}) {
			t.Fatal("answer action outlived the live route")
		}
	}
}

func TestFormSettlementNeedsTheCompleteObservedAnswer(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"same", "closed_as_sent"}, {"different", "closed_otherwise"}, {"partial", "closed_unknown"}, {"no evidence", "closed_unknown"}, {"new occurrence", "closed_unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, ask, in := newForm(t)
			f.read(t, 1, askedItem(time1))
			submitForm(t, f, in, true)
			close := RequestUpdate{RunNative: "u1", Native: "q1", State: "answered", Decision: "answered", Answers: in.frozen().Answers}
			var r Reading
			switch tc.name {
			case "different":
				(*close.Answers)[1].Text = "different"
			case "partial":
				*close.Answers = (*close.Answers)[:1]
			case "no evidence":
				close.Answers = nil
			case "new occurrence":
				r = askedItem(time2)
			}
			r.Requests = []RequestUpdate{close}
			f.read(t, 1, r)
			wantReceipt(t, f.s, "submit", "settled", tc.want)
			if tc.name == "same" {
				next := askedItem(time2)
				ask.Occurrence = "second"
				next.Messages[0].Item.Question.Occurrence = ask.Occurrence
				next.Requests = []RequestUpdate{ask}
				f.read(t, 1, next)
				record := requestRecord(t, f.s, in.RequestID)
				if record.State != "open" || record.Outcome != nil {
					t.Fatal("new occurrence was still answered")
				}
			}
		})
	}
}

func TestFormAndScalarTextNeverReachTheDatabaseOrJournal(t *testing.T) {
	for _, scalar := range []bool{false, true} {
		f, _, in := newForm(t)
		s := f.s
		if scalar {
			id := openRequest(t, f, "q2")
			q := requestRecord(t, s, id)
			in.RequestID, in.RequestRev, in.ChoiceID, in.Text, in.Answers = id, q.Rev, "once", typedValue, nil
		}
		w := submitForm(t, f, in, true)
		if w.Text != in.Text {
			t.Fatal("lost scalar input")
		}
		msg := askedItem(time1)
		body := msg.Messages[0].Item.Question
		body.Answered = map[string][]string{"0": {typedValue}}
		body.Questions[0].Secret = true
		body.Questions[0].Default = []string{typedValue}
		body.Questions[0].Options = []harness.Choice{{ID: "one", Label: typedValue}}
		f.read(t, 1, msg)
		if body.Answered["0"][0] != typedValue || len(body.Questions[0].Options) != 1 {
			t.Fatal("source mutated")
		}
		paths := must[[]string](t)(filepath.Glob(filepath.Join(s.opts.Dir, dbName+"*")))
		if len(paths) == 0 {
			t.Fatal("missing store")
		}
		for _, path := range paths {
			if bytes.Contains(must[[]byte](t)(os.ReadFile(path)), []byte(typedValue)) {
				t.Fatal("input persisted")
			}
		}
	}
}

func TestFormHistoryKeepsPicksOnlyOnTheirOwnNonsecretField(t *testing.T) {
	body := &harness.QuestionBody{
		Questions: []harness.Question{
			{ID: "one", Multi: true, AllowText: true, Options: []harness.Choice{{ID: "A"}, {ID: "B"}}},
			{ID: "two", AllowText: true},
			{ID: "three", Options: []harness.Choice{{ID: "C"}}},
		},
		Answered: map[string][]string{"one": {"B", typedValue, "A"}, "two": {"A"}, "three": {"C"}},
	}
	item := &harness.Item{Kind: harness.KindQuestion, Question: body}
	got := withoutAnswerText(item).Question
	if !reflect.DeepEqual(got.Answered, map[string][]string{"one": {"B", "A"}, "two": {}, "three": {"C"}}) ||
		!slices.Equal(got.AnsweredInWords, []string{"one", "two"}) {
		t.Fatal("lost picks or kept free text")
	}
	if !reflect.DeepEqual(got, withoutAnswerText(&harness.Item{Question: got}).Question) {
		t.Fatal("filter lost its own markers")
	}
	body.Questions[1].Secret = true
	got = withoutAnswerText(item).Question
	if len(got.AnsweredInWords) != 0 || len(got.Answered) != 3 {
		t.Fatal("secret closure should contain no values")
	}
	for _, values := range got.Answered {
		if len(values) != 0 {
			t.Fatal("answer on mixed secret request")
		}
	}
}

// A hook leaves the waiting set as it consumes the answer, before the
// transcript can close the question or the receipt can be acknowledged.
func TestFormRouteDisappearingDoesNotReplaceAnAnswerInFlight(t *testing.T) {
	for _, ack := range []bool{false, true} {
		f, ask, in := newForm(t)
		w := submitForm(t, f, in, true)
		ask.ResponseMode = "terminal"
		f.read(t, 1, Reading{Requests: []RequestUpdate{ask}})
		if q := requestRecord(t, f.s, in.RequestID); q.State != "claimed" || q.ResponseMode != "terminal" {
			t.Fatalf("lost the single claim when its hook went away: %s/%s", q.State, q.ResponseMode)
		}
		if ack {
			if err := f.s.RecordAnswer(ctx, w.EffectID, AnswerAcknowledged, ""); err != nil {
				t.Fatal(err)
			}
			wantReceipt(t, f.s, "submit", "applied", "")
		} else {
			f.read(t, 1, Reading{Requests: []RequestUpdate{{RunNative: "u1", Native: "q1", State: "answered", Decision: "answered", Answers: in.Answers}}})
			wantReceipt(t, f.s, "submit", "settled", "closed_as_sent")
		}
	}
}

func TestFormRouteLossWithdrawsOnlyBeforeDispatch(t *testing.T) {
	for _, claimed := range []bool{false, true} {
		f, ask, in := newForm(t)
		w := submitForm(t, f, in, claimed)
		if claimed {
			if err := f.s.RecordAnswer(ctx, w.EffectID, AnswerAmbiguous, ""); err != nil {
				t.Fatal(err)
			}
		}
		for _, mode := range []string{"terminal", "live"} {
			ask.ResponseMode = mode
			f.read(t, 1, Reading{Requests: []RequestUpdate{ask}})
		}
		if !claimed {
			wantReceipt(t, f.s, "submit", "withdrawn", "request_changed")
			continue
		}
		wantReceipt(t, f.s, "submit", "uncertain", "delivery_unknown")
		q := requestRecord(t, f.s, in.RequestID)
		in.RequestRev = q.Rev
		got := must[Receipt](t)(f.s.Accept(ctx, "phone", "next", in))
		if q.State != "uncertain" || got.Reason != "answer_uncertain" {
			t.Fatalf("a returning route reopened an uncertain answer: %s/%s", q.State, got.Reason)
		}
	}
}
