package dispatch

import (
	"errors"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// Keep the screen approval and the workspace in their own files, as the
// helper does. Only the initial open gets an explicit flush.
func restartableTypedRig(t *testing.T) *typedRig {
	t.Helper()
	path := filepath.Join(t.TempDir(), "approvals.json")
	r := typedRigAt(t, "claude", time.Hour, claudeDialog(t), path, func(a *approval.Store) {
		a.CommandAsked(answerSession, "touch a.txt")
	})
	r.apr.Flush()
	return r
}

// Interrupt dispatch where the test installed Goexit. Never give a
// pending approval write a chance to catch up by flushing on shutdown.
func (r *typedRig) crash(t *testing.T) (checked, marked bool) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		q := r.request
		got, err := r.svc.Command(t.Context(), "owner", "k1", store.Answer{ConversationID: "chat", Generation: "g",
			RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev, ChoiceID: "1"})
		t.Errorf("answer returned before the crash: %+v, %v", got, err)
	}()
	<-done
	return r.restart(t)
}

func (r *typedRig) restart(t *testing.T) (checked, marked bool) {
	t.Helper()
	r.svc.Close()
	if err := r.db.Close(); err != nil {
		t.Fatal(err)
	}
	r.pane.look, r.pane.react, r.pane.captureErr = nil, nil, nil
	r.apr = approval.New(r.aprConfig)
	t.Cleanup(r.apr.Flush)
	db, err := store.Open(t.Context(), r.opts)
	if err != nil {
		t.Fatal(err)
	}
	r.db = db
	if _, err := db.RecoverAnswers(t.Context(), func(effect string) bool {
		checked, marked = true, r.apr.AnswerMarked(effect)
		return marked
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.apr.ReconcileWithdrawals(t.Context(), db.AnswerWithdrawn); err != nil {
		t.Fatal(err)
	}
	if id := r.open(t); id != r.native {
		t.Fatal("the restored approval changed identity")
	}
	r.request = r.find(t, r.native)
	r.svc = Start(t.Context(), db, nil, r.roster, quietRoster{r.roster})
	r.svc.SetAnswers(r.apr, &fakeAgent{})
	t.Cleanup(r.svc.Close)
	return checked, marked
}

// A crash before the claim: nothing was typed, and the restarted helper
// withdraws the answer.
func TestACrashBeforeTheClaimTypesNothing(t *testing.T) {
	r := restartableTypedRig(t)
	q := r.request
	if _, _, err := r.db.Admit(t.Context(), "owner", "k1", store.Answer{ConversationID: "chat", Generation: "g", RunID: q.RunID,
		RequestID: q.ID, RequestRev: q.Rev, ChoiceID: "1"}, store.Admission{ConversationID: "chat", Generation: "g"}); err != nil {
		t.Fatal(err)
	}
	r.restart(t)
	wantState(t, r.receipt(t, "k1"), "withdrawn", "not_sent")
	wantTyped(t, r.pane.keys())
}

// Dispatch has claimed the request but the approval store has no mark.
// The old command is withdrawn. Only a fresh answer sends a key.
func TestACrashAfterTheClaimBeforeTheMarkReleasesTheRequest(t *testing.T) {
	r := restartableTypedRig(t)
	r.svc.beforeCall = runtime.Goexit
	if checked, marked := r.crash(t); !checked || marked {
		t.Fatalf("checked %v, marked %v", checked, marked)
	}
	wantState(t, r.receipt(t, "k1"), "withdrawn", "not_sent")
	wantTyped(t, r.pane.keys())
	wantState(t, r.answer(t, "k2", "2"), "accepted", "")
	wantTyped(t, r.pane.keys(), "2")
}

// Recovery must also find a durable mark made just before StartAnswer.
func TestACrashAfterTheMarkBeforeStartingHoldsBothSurfaces(t *testing.T) {
	r := restartableTypedRig(t)
	r.svc.beforeStart = runtime.Goexit
	if checked, marked := r.crash(t); !checked || !marked {
		t.Fatalf("checked %v, marked %v", checked, marked)
	}
	wantState(t, r.receipt(t, "k1"), "uncertain", "delivery_unknown")
	wantState(t, r.answer(t, "k2", "2"), "refused", approval.TypedInDoubt)
	if err := r.apr.Answer(t.Context(), r.native, "option:2", wire.ByPhone); err == nil {
		t.Fatal("a second answer went out from the phone")
	}
	wantTyped(t, r.pane.keys())
}

// A crash on the confirm key leaves the receipt uncertain even without
// consulting the shared mark. The person cannot send that answer again.
func TestACrashAfterTheClaimIsNeverTypedAgain(t *testing.T) {
	r := restartableTypedRig(t)
	r.pane.react = func([]string) string { runtime.Goexit(); return "" }
	if checked, _ := r.crash(t); checked {
		t.Fatal("a started answer depended on the approval mark")
	}
	k1 := r.receipt(t, "k1")
	wantState(t, k1, "uncertain", "delivery_unknown")
	wantTyped(t, r.pane.keys(), "1")
	q := r.find(t, r.native)
	again, err := r.db.Accept(t.Context(), "owner", "k2", store.Resolve{ConversationID: "chat", Generation: "g",
		OriginalCommandID: "k1", ReceiptRev: k1.Rev, Decision: "send_again", RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev, ChoiceID: "1"})
	if err != nil || again.State != "refused" || again.Reason != "unsafe_retry" {
		t.Fatalf("send again %+v %v", again, err)
	}
	wantTyped(t, r.pane.keys(), "1")
}

// A capture failure before the first key withdraws the command. The
// helper can die after committing that receipt but before dropping its
// shared mark. Neither device must inherit a false block.
func TestACrashAfterWithdrawalBeforeUnmarkingAllowsRetry(t *testing.T) {
	for _, road := range []string{"phone", "desktop"} {
		t.Run(road, func(t *testing.T) {
			r := restartableTypedRig(t)
			r.pane.captureErr = errors.New("cannot capture")
			r.svc.afterRecord = runtime.Goexit
			r.crash(t)
			wantState(t, r.receipt(t, "k1"), "withdrawn", approval.TypedUnavailable)
			wantTyped(t, r.pane.keys())
			if road == "phone" {
				if err := r.apr.Answer(t.Context(), r.native, "option:2", wire.ByPhone); err != nil {
					t.Fatal(err)
				}
			} else {
				wantState(t, r.answer(t, "k2", "2"), "accepted", "")
			}
			wantTyped(t, r.pane.keys(), "2")
		})
	}
}
