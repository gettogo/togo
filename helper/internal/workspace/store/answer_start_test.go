package store

import (
	"errors"
	"os"
	"testing"
)

// claimForAnswer stops at the durable claim, before the shared mark.
func claimForAnswer(t *testing.T, feedName string) (*Store, *feed, string, string) {
	t.Helper()
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	answer(t, s, "k3", q, "once")
	id := effectOf(t, s, "k3")
	res := must[ClaimResult](t)(s.Claim(ctx, ClaimRequest{EffectID: id, Mark: Mark{Feed: feedName, Identity: "g1"}, Correlation: "k3"}))
	if !res.Claimed {
		t.Fatalf("answer not claimed: %+v", res)
	}
	return s, f, q, id
}

func TestAnUnmarkedPreparingAnswerIsWithdrawnOnRestart(t *testing.T) {
	s, f, q, id := claimForAnswer(t, PreparingAnswer)
	s = reopen(t, s)
	if err := s.StartAnswer(ctx, id); err == nil {
		t.Fatal("a new process started the old claim")
	}
	var checked []string
	if n := must[int](t)(s.RecoverAnswers(ctx, func(effect string) bool {
		checked = append(checked, effect)
		return false
	})); n != 1 || len(checked) != 1 || checked[0] != id {
		t.Fatalf("recovered %d claims, checked %v", n, checked)
	}
	wantReceipt(t, s, "k3", "withdrawn", "not_sent")
	if state, owner := requestState(t, s, q); state != "open" || owner != "" {
		t.Fatalf("request %s by %q", state, owner)
	}
	if work := must[[]Work](t)(s.Select(ctx, 10)); len(work) != 0 {
		t.Fatal("the old answer was queued again")
	}
	f.s = s
	if r := answer(t, s, "again", q, "deny"); r.State != "accepted" || !claim(t, s, effectOf(t, s, "again"), f, "again").Claimed {
		t.Fatalf("a fresh answer could not take the request: %+v", r)
	}
}

func TestRecoveryKeepsAnAnswerThatCouldHaveGoneOut(t *testing.T) {
	for _, c := range []struct {
		name, feed           string
		start, check, marked bool
	}{
		{"shared mark before start", PreparingAnswer, false, true, true},
		{"started without remaining mark", PreparingAnswer, true, true, false},
		{"no checker", PreparingAnswer, false, false, false},
		{"ordinary answer", "answer", false, true, false},
		{"legacy claim", "transcript", false, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, f, q, id := claimForAnswer(t, c.feed)
			if c.start {
				for range 2 {
					if err := s.StartAnswer(ctx, id); err != nil {
						t.Fatal(err)
					}
				}
			}
			s = reopen(t, s)
			if c.check {
				var checked []string
				must[int](t)(s.RecoverAnswers(ctx, func(effect string) bool {
					checked = append(checked, effect)
					return effect == id && c.marked
				}))
				if c.marked && (len(checked) != 1 || checked[0] != id) || !c.marked && len(checked) != 0 {
					t.Fatalf("checked %v", checked)
				}
			} else {
				recovered(t, s)
			}
			wantReceipt(t, s, "k3", "uncertain", "delivery_unknown")
			answer(t, s, "again", q, "deny")
			wantReceipt(t, s, "again", "refused", "answer_uncertain")
			f.s = s
			f.read(t, 1, closure("answered", "allowed", "once"))
			wantReceipt(t, s, "k3", "settled", "closed_as_sent")
		})
	}
}

func TestStartAnswerNeedsALiveAnswerClaim(t *testing.T) {
	s, _, _, id := claimForAnswer(t, PreparingAnswer)
	recordAnswer(t, s, AnswerNotSent, "")
	if err := s.StartAnswer(ctx, id); err == nil {
		t.Fatal("started a withdrawn answer")
	}
	s, f, _, id := claimForAnswer(t, PreparingAnswer)
	f.read(t, 1, Reading{Requests: []RequestUpdate{{RunNative: "u1", Native: "q1", Question: "Delete everything?",
		ResponseMode: "live", State: "open", Action: actionFor(), Choices: choicesFor()}}})
	if err := s.StartAnswer(ctx, id); err == nil {
		t.Fatal("started an answer to a superseded question")
	}

	s, _ = openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	send(t, s, "prompt", "hello")
	prompt := effectOf(t, s, "prompt")
	res := must[ClaimResult](t)(s.Claim(ctx, ClaimRequest{EffectID: prompt, Mark: Mark{Feed: PreparingAnswer, Identity: "g1"}, Correlation: "hello"}))
	if !res.Claimed {
		t.Fatal("prompt not claimed")
	}
	if err := s.StartAnswer(ctx, prompt); err == nil {
		t.Fatal("started a prompt as an answer")
	}
	s = reopen(t, s)
	must[int](t)(s.RecoverAnswers(ctx, func(string) bool { return false }))
	wantReceipt(t, s, "prompt", "uncertain", "delivery_unknown")
}

func TestStartAnswerRequiresAFlushedRecord(t *testing.T) {
	s, _, _, id := claimForAnswer(t, PreparingAnswer)
	saved := syncRecord
	t.Cleanup(func() { syncRecord = saved })
	syncRecord = func(*os.File) error { return errors.New("flush failed") }
	if err := s.StartAnswer(ctx, id); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("permission to answer without a durable record: %v", err)
	}
	syncRecord = saved
	if err := s.StartAnswer(ctx, id); err != nil {
		t.Fatalf("could not flush the same live claim again: %v", err)
	}
}
