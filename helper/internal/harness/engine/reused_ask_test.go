package engine

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
)

// An answer that names only a request's number, made for a request that has
// closed, goes to no other that is open under the number.
func TestAnAnswerDoesNotOutliveItsRequestNumber(t *testing.T) {
	const target = "frm_9~ses_1"
	at := time.Unix(100, 0)
	ask := func(command, occurrence string, at time.Time, answered map[string][]string) harness.Item {
		x := plainQuestion("Run it?")
		x.At, x.Question.Occurrence, x.Question.Answered = at, occurrence, answered
		x.Question.Inspection = inspection.New(wire.SubjectCommand, command, wire.SourceHook)
		return x
	}
	done := map[string][]string{"a": {"yes"}}
	for name, tc := range map[string]struct {
		id   string
		then func(e *Engine, s *sess) // from the first request to the one open now
		open bool                     // the answer is for the one open now
	}{
		"answered, then another": {"s_reused001", func(_ *Engine, s *sess) {
			s.publishLocked([]harness.Item{ask("one", "1", at, done)}, nil)
			s.publishLocked([]harness.Item{ask("two", "2", at.Add(time.Second), nil)}, nil)
		}, false},
		"the same command again": {"s_reused002", func(_ *Engine, s *sess) {
			s.publishLocked([]harness.Item{ask("one", "1", at, done)}, nil)
			s.publishLocked([]harness.Item{ask("one", "2", at, nil)}, nil)
		}, false},
		"updated since": {"s_reused004", func(_ *Engine, s *sess) {
			s.publishLocked([]harness.Item{ask("one", "1", at, done)}, nil)
			for range 2 {
				s.publishLocked([]harness.Item{ask("two", "2", at.Add(time.Second), nil)}, nil)
			}
		}, false},
		"the agent restarted": {"s_reused005", func(_ *Engine, s *sess) {
			s.publishLocked(s.unansweredLocked(), nil)
			s.forgetQuestionsLocked()
			s.publishLocked([]harness.Item{ask("two", "2", at.Add(time.Second), nil)}, nil)
		}, false},
		"another conversation": {"s_reused006", func(_ *Engine, s *sess) {
			s.startOverLocked("")
			s.publishLocked([]harness.Item{ask("two", "2", at.Add(time.Second), nil)}, nil)
		}, false},
		"still the first": {"s_reused007", func(_ *Engine, s *sess) {
			s.publishLocked([]harness.Item{ask("one", "1", at, nil)}, nil)
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			e, sent := formEngine(t, tc.id, ask("one", "1", at, nil))
			s, err := e.served(t.Context(), tc.id)
			if err != nil {
				t.Fatal(err)
			}
			s.mu.Lock()
			tc.then(e, s)
			s.mu.Unlock()
			res := answerForm(t, e, tc.id, target, `{"a":["yes"]}`)
			if tc.open {
				if res.Result != harness.ResultApplied || sent() == "" {
					t.Fatalf("its own answer: %+v, sent %q", res, sent())
				}
				return
			}
			if res.Result != harness.ResultFailed || res.Reason != harness.ReasonChanged || sent() != "" {
				t.Fatalf("a stale answer: %+v, sent %q", res, sent())
			}
			// Tied to the question open now, an answer still goes.
			it, _ := e.log.Get(tc.id, target)
			res, err = e.Act(WithQuestion(t.Context(), printOf(it)), harness.ActionRequest{Session: tc.id, Action: harness.ActionAnswer, Target: target,
				Args: map[string]json.RawMessage{"answers": json.RawMessage(`{"a":["yes"]}`)}})
			if err != nil || res.Result != harness.ResultApplied || sent() == "" {
				t.Fatalf("a tied answer: %+v, sent %q", res, sent())
			}
		})
	}
}

// Replacing the endpoint discards the mapper and builds a new session.
// A delayed reply can still arrive with the old session and request IDs.
func TestAnAnswerDoesNotOutliveItsEndpoint(t *testing.T) {
	const id, target = "s_reused055", "frm_9~ses_1"
	ask := func(command, key string) harness.Item {
		x := plainQuestion("Run it?")
		x.Question.Occurrence = key
		x.Question.Inspection = inspection.New(wire.SubjectCommand, command, wire.SourceHook)
		return x
	}
	e, sent := formEngine(t, id, ask("one", "1"))
	old, err := e.served(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	e.replaceEndpoint(old)
	fresh, err := e.served(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	fresh.mu.Lock()
	fresh.publishLocked([]harness.Item{ask("two", "2")}, nil)
	fresh.mu.Unlock()
	res := answerForm(t, e, id, target, "{\"a\":[\"yes\"]}")
	if res.Result != harness.ResultFailed || res.Reason != harness.ReasonChanged || sent() != "" {
		t.Fatalf("a stale answer: %+v, sent %q", res, sent())
	}
}
