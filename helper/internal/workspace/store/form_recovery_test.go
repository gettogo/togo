package store

import (
	"errors"
	"testing"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// Restart with the whole answer admitted, on either side of the dispatch
// claim. The agent is still waiting on the same form in both cases.
func restartForm(t *testing.T, claimed bool) (*feed, RequestUpdate, Answer) {
	t.Helper()
	s, _ := openTest(t)
	recovered(t, s)
	f, ask := projectionFeed(t, s)
	open := must[[]OpenRequest](t)(s.OpenRequests(ctx, "session"))
	if len(open) != 1 {
		t.Fatalf("got %d requests, want one", len(open))
	}
	q := requestRecord(t, s, open[0].ID)
	in := Answer{ConversationID: q.ConversationID, Generation: q.Generation, RunID: q.RunID, RequestID: q.ID,
		RequestRev: q.Rev, Answers: &[]workspace.FieldAnswer{
			{QuestionID: "where", OptionIDs: []string{"local"}},
			{QuestionID: "name", Text: "Report "},
		}}
	r, w, err := s.Admit(ctx, "phone", "first", in, Admission{})
	if err != nil || r.State != "accepted" || w.Kind != "answer" || w.Answers == nil || len(*w.Answers) != 2 {
		t.Fatalf("expected one whole answer at admission, got %s/%s, %v", r.State, r.Reason, err)
	}
	if claimed && !claim(t, s, w.EffectID, f, "first").Claimed {
		t.Fatal("dispatch did not claim the answer")
	}
	f.s = reopen(t, s)
	recovered(t, f.s)
	f.read(t, 1, Reading{Requests: []RequestUpdate{ask}})
	original := must[Receipt](t)(f.s.ReadReceipt(ctx, "first"))
	replay, work, err := f.s.Admit(ctx, "phone", "first", in, Admission{})
	if err != nil || replay != original || work.EffectID != "" || work.Answers != nil {
		t.Fatalf("replay after restart must return only the current receipt, got %+v, %v", replay, err)
	}
	changed := append([]workspace.FieldAnswer(nil), (*in.Answers)...)
	changed[1].Text = "Report"
	other := in
	other.Answers = &changed
	if _, err := f.s.Accept(ctx, "phone", "first", other); !errors.Is(err, ErrCommandReused) {
		t.Fatalf("changed text replay after restart: %v", err)
	}
	noFormRedelivery(t, f.s)
	return f, ask, in
}

// Neither a replay nor a resolution may enqueue a second effect.
func noFormRedelivery(t *testing.T, s *Store) {
	t.Helper()
	var effects int
	if err := s.read.QueryRow("SELECT count(*) FROM effect").Scan(&effects); err != nil {
		t.Fatal(err)
	}
	if effects != 1 || len(must[[]Work](t)(s.Select(ctx, 10))) != 0 {
		t.Fatalf("want one original effect and no selectable work, got %d effects", effects)
	}
}

func TestQueuedFormReopensForAReviewedSubmissionAfterRestart(t *testing.T) {
	f, _, in := restartForm(t, false)
	s := f.s
	wantReceipt(t, s, "first", "withdrawn", "not_sent")
	items, _, _ := readAll(t, s, SnapshotRequest{Forms: true})
	q := items["request/"+in.RequestID].(*workspace.Request)
	if q.State != "open" || q.CommandID != "" || q.Rev == in.RequestRev || q.Form == nil || len(q.Form.Questions) != 2 {
		t.Fatal("the whole form must reopen unclaimed at a new revision")
	}
	in.RequestRev = q.Rev
	r, w, err := s.Admit(ctx, "phone", "reviewed", in, Admission{})
	if err != nil || r.State != "accepted" || w.EffectID == "" || w.EffectID == effectOf(t, s, "first") {
		t.Fatalf("reviewed submission: %+v, %v", r, err)
	}
	wantReceipt(t, s, "first", "withdrawn", "not_sent")
}

func uncertainFormDecision(t *testing.T, s *Store, in Answer) Resolve {
	t.Helper()
	wantReceipt(t, s, "first", "uncertain", "delivery_unknown")
	r := must[Receipt](t)(s.ReadReceipt(ctx, "first"))
	q := requestRecord(t, s, in.RequestID)
	if q.State != "uncertain" || q.CommandID != r.ID || q.Rev == in.RequestRev || q.Outcome != nil {
		t.Fatal("the request must still name the original uncertain submission without an outcome")
	}
	return Resolve{ConversationID: q.ConversationID, Generation: q.Generation, OriginalCommandID: r.ID,
		ReceiptRev: r.Rev, Decision: "arrived", RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev, Form: true}
}

func TestClaimedFormAfterRestartTakesAnObservationButNoRetry(t *testing.T) {
	f, _, in := restartForm(t, true)
	s := f.s
	decision := uncertainFormDecision(t, s, in)
	retry := decision
	retry.Decision = "send_again"
	r := must[Receipt](t)(s.Accept(ctx, "phone", "retry", retry))
	if r.State != "refused" || r.Reason != "answer_not_retained" || r.CurrentRev != decision.ReceiptRev ||
		r.OriginalCommandID != "first" || r.RequestID != in.RequestID || r.RunID != in.RunID {
		t.Fatalf("retry without the original input: %+v", r)
	}
	arrived := must[Receipt](t)(s.Accept(ctx, "phone", "observed", decision))
	if arrived.State != "applied" || arrived.OriginalCommandID != "first" {
		t.Fatalf("arrival observation: %+v", arrived)
	}
	s = reopen(t, s)
	recovered(t, s)
	if replay := must[Receipt](t)(s.Accept(ctx, "phone", "observed", decision)); replay != arrived {
		t.Fatalf("arrival replay changed: %+v", replay)
	}
	uncertainFormDecision(t, s, in)
	original := must[Receipt](t)(s.ReadReceipt(ctx, "first"))
	if original.Resolution != "arrived" || original.ResolutionCommandID != "observed" || original.Rev == decision.ReceiptRev {
		t.Fatalf("observation was lost: %+v", original)
	}
	retry.ReceiptRev = original.Rev
	must[Receipt](t)(s.Accept(ctx, "phone", "again", retry))
	wantReceipt(t, s, "again", "refused", "conflict")
	noFormRedelivery(t, s)
}

func TestFormResolutionMustNameTheSameAttempt(t *testing.T) {
	f, ask, in := restartForm(t, true)
	s := f.s
	decision := uncertainFormDecision(t, s, in)
	before := must[Receipt](t)(s.ReadReceipt(ctx, "first"))
	mixed := decision
	mixed.ChoiceID = "local"
	if _, err := s.Accept(ctx, "phone", "mixed", mixed); !errors.Is(err, ErrInvalid) {
		t.Fatalf("mixed scalar and form resolution: %v", err)
	}
	if _, err := s.ReadReceipt(ctx, "mixed"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("malformed resolution must not be admitted: %v", err)
	}
	refuse := func(id string, input Resolve) {
		t.Helper()
		r := must[Receipt](t)(s.Accept(ctx, "phone", id, input))
		if r.State != "refused" || r.Reason != "conflict" {
			t.Fatalf("wrong attempt %s: %+v", id, r)
		}
	}
	scalar := mixed
	scalar.Form = false
	refuse("scalar", scalar)
	wrong := decision
	wrong.RequestRev = in.RequestRev
	refuse("old-request", wrong)
	wrong = decision
	wrong.ReceiptRev = "1"
	refuse("old-receipt", wrong)
	wrong = decision
	wrong.RunID = "another-run"
	refuse("wrong-run", wrong)
	if got := must[Receipt](t)(s.ReadReceipt(ctx, "first")); got != before {
		t.Fatalf("refusal changed the original receipt: %+v", got)
	}

	// A later ask can have the very same ID. Even supplying both latest
	// revisions cannot turn it into the ask this answer was meant for.
	ask.Form.Questions[1].Prompt = "Who should review?"
	f.read(t, 1, Reading{Requests: []RequestUpdate{ask}})
	decision.RequestRev = requestRecord(t, s, in.RequestID).Rev
	decision.ReceiptRev = must[Receipt](t)(s.ReadReceipt(ctx, "first")).Rev
	refuse("new-ask", decision)
	if state, owner := requestState(t, s, in.RequestID); state != "open" || owner != "" {
		t.Fatalf("new ask is %s by %q", state, owner)
	}
	noFormRedelivery(t, s)

	// The request can even be uncertain again, but for another command.
	in.RequestRev = decision.RequestRev
	r, w, err := s.Admit(ctx, "phone", "k3", in, Admission{})
	if err != nil || r.State != "accepted" || !claim(t, s, w.EffectID, f, "k3").Claimed {
		t.Fatalf("second claim: %+v, %v", r, err)
	}
	recordAnswer(t, s, AnswerAmbiguous, "")
	q := requestRecord(t, s, in.RequestID)
	if q.State != "uncertain" || q.CommandID != "k3" {
		t.Fatal("expected the new attempt to be uncertain")
	}
	decision.RequestRev = q.Rev
	refuse("wrong-owner", decision)
	for _, id := range []string{"first", "k3"} {
		if got := must[Receipt](t)(s.ReadReceipt(ctx, id)); got.State != "uncertain" || got.Resolution != "" {
			t.Fatalf("wrong attempt resolved: %+v", got)
		}
	}
}
