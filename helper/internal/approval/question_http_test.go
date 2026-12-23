package approval

import (
	"bytes"
	"errors"
	"os"
	"testing"
	"time"
)

func TestHTTPAnswerSurvivesRestartUntilItsOwnListConfirmsClosure(t *testing.T) {
	cfg := Config{Path: keptPath(t)}
	first := New(cfg)
	defer first.Flush()
	begin := func(s *Store, session, scope, id string) {
		t.Helper()
		if _, err := s.BeginHTTPAnswer(ForQuestion(t.Context(), id, nil), session, scope); err != nil {
			t.Fatal(err)
		}
	}
	const forms = "ses_A/form"
	const permissions = "ses_A/permission"
	begin(first, "s", forms, "frm_waiting")
	begin(first, "s", forms, "frm_gone")
	begin(first, "s", permissions, "per_other")
	begin(first, "t", forms, "frm_gone")
	if err := first.saveQuestion(t.Context(), questionMark{Session: "s", Digest: digestOf("keys"), Started: time.Now()}); err != nil {
		t.Fatal(err)
	}

	// No flush before reading. The answer can leave as soon as Begin returns.
	b, err := os.ReadFile(cfg.Path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("frm_waiting")) || bytes.Contains(b, []byte("ses_A")) {
		t.Fatal("saved a raw question or list identity")
	}
	second := New(cfg)
	defer second.Flush()
	_, err = second.BeginHTTPAnswer(ForQuestion(t.Context(), "frm_waiting", nil), "s", forms)
	var doubt *DoubtError
	if !errors.As(err, &doubt) {
		t.Fatalf("repeat after restart: %v", err)
	}
	begin(second, "s", forms, "frm_new")
	second.ReconcileHTTPAnswers("s", forms, []string{"frm_waiting"})
	second.Flush()
	third := New(cfg)
	defer third.Flush()
	if third.QuestionInDoubt("s", "frm_gone") || !third.QuestionInDoubt("t", "frm_gone") {
		t.Fatal("an absent form closes only in its own session")
	}
	for _, id := range []string{"frm_waiting", "frm_new", "per_other", "keys"} {
		if !third.QuestionInDoubt("s", id) {
			t.Fatalf("lost %s while reconciling the forms", id)
		}
	}
	third.ReconcileHTTPAnswers("s", permissions, nil)
	if third.QuestionInDoubt("s", "per_other") || !third.QuestionInDoubt("s", "frm_waiting") {
		t.Fatal("the empty permission list must clear only permissions")
	}
}

func TestHTTPAnswerReleaseCannotClearANewerAttempt(t *testing.T) {
	s := New(Config{Path: keptPath(t), Clock: func() time.Time { return time.Unix(123, 0) }})
	defer s.Flush()
	ctx := ForQuestion(t.Context(), "request", nil)
	first, err := s.BeginHTTPAnswer(ctx, "s", "forms")
	if err != nil {
		t.Fatal(err)
	}
	s.QuestionClosed("s", "request")
	second, err := s.BeginHTTPAnswer(ctx, "s", "forms")
	if err != nil {
		t.Fatal(err)
	}
	first()
	if !s.QuestionInDoubt("s", "request") {
		t.Fatal("late release cleared the later attempt")
	}
	second()
	if s.QuestionInDoubt("s", "request") {
		t.Fatal("the unsent attempt stayed in doubt")
	}
}

func TestHTTPAnswerRequiresAPinAndRechecksItAfterSaving(t *testing.T) {
	cfg := Config{Path: keptPath(t)}
	s := New(cfg)
	defer s.Flush()
	if _, err := s.BeginHTTPAnswer(t.Context(), "s", "forms"); err == nil {
		t.Fatal("a persistent reply went ahead unpinned")
	}
	checked := false
	ctx := ForQuestion(t.Context(), "item", func() bool {
		checked = true
		if _, err := os.Stat(cfg.Path); err != nil {
			t.Fatal("checked the target before the mark was saved")
		}
		return false
	})
	if _, err := s.BeginHTTPAnswer(ctx, "s", "forms"); !checked || err == nil || s.QuestionInDoubt("s", "item") {
		t.Fatal("a changed question must stop the answer and release the mark")
	}
	s.Flush()
	s.saver.write = func(string, []byte) error { return errors.New("disk full") }
	if _, err := s.BeginHTTPAnswer(ForQuestion(t.Context(), "item", nil), "s", "forms"); err == nil || s.QuestionInDoubt("s", "item") {
		t.Fatal("a failed write must stop the answer and release the mark")
	}
}

func TestHTTPAnswerWithoutPersistence(t *testing.T) {
	s := New(Config{})
	release, err := s.BeginHTTPAnswer(t.Context(), "s", "forms")
	if err != nil {
		t.Fatal(err)
	}
	release()
	if _, err := s.BeginHTTPAnswer(ForQuestion(t.Context(), "item", func() bool { return false }), "s", "forms"); err == nil {
		t.Fatal("an in-memory reply still needs to recheck its target")
	}
}
