package dispatch

import (
	"runtime"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
)

// A cached action can still name the old option. Deny is special: even
// an ask with no options normally accepts it. Neither can take the offer.
func (r *ompRig) checkHeldNotification(t *testing.T, id string) {
	t.Helper()
	for _, decision := range []string{"option:1", "deny"} {
		if err := r.Answer(id, decision); err == nil {
			t.Fatalf("the notification accepted %q while the answer was in doubt", decision)
		}
	}
	a, ok := r.Approvals.Waiting(id)
	if !ok || a.OfferID == "" || len(a.Options) != 0 || a.AllowText || a.Answerable == nil || *a.Answerable {
		t.Fatal("the original offer must remain pending without answer buttons")
	}
}

// The store has announced the ask but OpenAsk has not returned to the
// engine. Hold it by the reservation, even without the returned id.
func TestALiveOMPAnswerInDoubtKeepsItsNotificationReadOnly(t *testing.T) {
	var release func()
	r := newOMPRig(t, support.NewEnv(t, 10*time.Minute), enginetest.NewID(), ompTTY, "one", "v19/ask-open", func(r *ompRig) {
		_, release = r.GateAsks()
		t.Cleanup(release)
	})
	in := ompAnswer(r.request(t, true), "color", "Green")
	offer := r.WaitPending(1, 20*time.Second)[0]
	if len(offer.Options) != 3 {
		t.Fatal("the notification never offered the colors")
	}
	r.react = func(string) bool { r.show("v19/ask-yes-no"); return true }
	wantState(t, r.submit(t, "first", in), "uncertain", "delivery_unknown")
	r.show("v19/ask-open")
	r.checkHeldNotification(t, offer.RequestID)
	release()
	wantState(t, r.submit(t, "again", in), "refused", approval.TypedInDoubt)
	r.wantKeys(t, "Down")

	// The record must still be able to settle the original pending offer.
	_, result := ompRecords(t, "one")
	r.write(t, result, "one", "call_1")
	r.WaitPending(0, 20*time.Second)
	if _, ok := r.Approvals.Ended(offer.RequestID); !ok {
		t.Fatal("the recorded answer did not settle the original offer")
	}
}

// Enter went out, but the helper never got a result. Show the original
// dialog again so the screen itself cannot prevent a second submission.
// The other device must wait for OMP, even after the helper restarts.
func TestAnOMPAnswerAtEnterSurvivesRestartOnTheOtherDevice(t *testing.T) {
	for _, from := range []string{"phone", "desktop"} {
		t.Run(from, func(t *testing.T) {
			r := oneOMP(t, "one", "v19/ask-open")
			first := r.request(t, true)
			in := ompAnswer(first, "color", "Green")
			r.react = func(key string) bool {
				if key == "Enter" {
					runtime.Goexit()
				}
				return false
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				if from == "phone" {
					r.Act("answer", "ask-call_1", map[string]any{"answers": map[string]any{"color": []string{"Green"}}})
				} else {
					r.svc.Command(t.Context(), "owner", "first", in)
				}
				t.Error("answer returned before the helper died")
			}()
			<-done
			keys := []string{"Down", "Space", "Tab", "BTab", "BTab", "Tab", "Enter"}
			r.wantKeys(t, keys...)
			r.react = nil
			r.show("v19/ask-open")
			r.restart(t)
			var held string
			r.waitAsk(t, func(id string, q *harness.QuestionBody) bool {
				if id != "ask-call_1" || q == nil || q.RequestID == "" {
					return false
				}
				held = q.RequestID
				return q.Answerable != nil && !*q.Answerable
			})
			r.checkHeldNotification(t, held)
			if from == "phone" {
				again := r.request(t, false)
				if again.ID != first.ID {
					t.Fatal("the restored question changed identity")
				}
				wantState(t, r.submit(t, "retry", ompAnswer(again, "color", "Green")), "refused", approval.TypedTerminal)
			} else {
				got, err := r.db.ReadReceipt(t.Context(), "first")
				if err != nil {
					t.Fatal(err)
				}
				wantState(t, got, "uncertain", "delivery_unknown")
				if res := r.phone(t, "color", "Green"); res.Result != harness.ResultFailed || res.Message != "An earlier answer may have reached this question. Check the terminal" {
					t.Fatalf("phone retry %+v", res)
				}
			}
			r.wantKeys(t, keys...)

			// OMP records the first answer, then asks the same thing anew.
			ask, result := ompRecords(t, "one")
			r.write(t, result, "one", "call_1")
			r.write(t, ask, "one", "call_2")
			r.waitAsk(t, func(id string, q *harness.QuestionBody) bool {
				return id == "ask-call_2" && q != nil && q.RequestID != ""
			})
			next := r.request(t, true)
			current := r.WaitPending(1, 20*time.Second)[0]
			if current.RequestID == held || len(current.Options) != 3 || current.Answerable != nil && !*current.Answerable {
				t.Fatal("the new question inherited the hold")
			}
			if next.ID == first.ID {
				t.Fatal("the next question reused the first request")
			}
			r.react = func(key string) bool {
				if key != "Enter" {
					return false
				}
				r.write(t, result, "one", "call_2")
				r.show("v19/ask-gone")
				return true
			}
			if from == "phone" {
				got := r.submit(t, "next", ompAnswer(next, "color", "Green"))
				if got.State != "accepted" && got.State != "settled" {
					t.Fatalf("next desktop answer %+v", got)
				}
			} else {
				got, err := r.db.ReadReceipt(t.Context(), "first")
				if err != nil {
					t.Fatal(err)
				}
				wantState(t, got, "settled", "closed_unknown")
				res, err := r.Act("answer", "ask-call_2", map[string]any{"answers": map[string]any{"color": []string{"Green"}}})
				if err != nil || res.Result != harness.ResultApplied {
					t.Fatalf("next phone answer %+v, %v", res, err)
				}
			}
			r.wantKeys(t, append(keys, keys...)...)
		})
	}
}
