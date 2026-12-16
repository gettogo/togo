package store

import "testing"

func TestUnclaimedNowEndsAtRestart(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	n := nowSend(t, s, "now")
	send(t, s, "later", "wait")
	s = reopen(t, s)
	recovered(t, s)
	if status, reason := receipt(t, s, "now"); status != "withdrawn" || reason != reasonNotSent || messageState(t, s, n.MessageID) != "withdrawn" {
		t.Fatalf("now after recovery: %s %s", status, reason)
	}
	selected := must[[]Work](t)(s.Select(ctx, 10))
	if len(selected) != 1 || selected[0].CommandID != "later" {
		t.Fatalf("work: %+v", selected)
	}
	if claim(t, s, effectOf(t, s, "now"), newFeed(s, "c1"), "x").Claimed {
		t.Fatal("stale now selection claimed")
	}
}

func TestWithdrawAndClaimAreExclusive(t *testing.T) {
	for _, order := range []string{"withdraw", "claim", "race"} {
		t.Run(order, func(t *testing.T) {
			s, _ := openTest(t)
			recovered(t, s)
			seedConversation(t, s, "c1")
			r := send(t, s, "k1", "go")
			id := effectOf(t, s, "k1")
			req := ClaimRequest{EffectID: id, Correlation: "go", Mark: newFeed(s, "c1").mark()}
			start, done := make(chan struct{}), make(chan struct{})
			var result ClaimResult
			var err error
			go func() { defer close(done); <-start; result, err = s.Claim(ctx, req) }()
			if order != "withdraw" {
				close(start)
			}
			if order == "claim" {
				<-done
			}
			stopped, stopErr := s.WithdrawPrompt(ctx, id)
			if order == "withdraw" {
				close(start)
			}
			<-done
			if err != nil || stopErr != nil || stopped == result.Claimed {
				t.Fatalf("withdraw=%v %v, claim=%+v %v", stopped, stopErr, result, err)
			}
			if stopped {
				if status, reason := receipt(t, s, "k1"); status != "withdrawn" || reason != reasonNotSent || messageState(t, s, r.MessageID) != "withdrawn" {
					t.Fatalf("receipt %s %s", status, reason)
				}
			} else if effectState(t, s, "k1") != "claimed" {
				t.Fatal("claim lost")
			}
			if must[bool](t)(s.WithdrawPrompt(ctx, id)) {
				t.Fatal("second stop won")
			}
		})
	}
}

func TestWithdrawCannotCancelAnswers(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	q := openRequest(t, newFeed(s, "c1"), "q1")
	answer(t, s, "a1", q, "once")
	if must[bool](t)(s.WithdrawPrompt(ctx, effectOf(t, s, "a1"))) || effectState(t, s, "a1") != "queued" {
		t.Fatal("cancelled an answer")
	}
}
