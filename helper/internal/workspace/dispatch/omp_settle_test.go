package dispatch

import (
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// Enter has gone to OMP, but another ask with identical words takes
// the link before the record arrives. Only the first ask was answered.
func TestAnOMPAnswerLeavesTheAskLinkedAfterEnterWaiting(t *testing.T) {
	for _, from := range []string{"phone", "desktop"} {
		t.Run(from, func(t *testing.T) {
			r := oneOMP(t, "one", "v19/ask-open")
			q := r.request(t, true)
			offer := r.WaitPending(1, 20*time.Second)[0]
			p := wire.AskParams{SessionID: &r.ID, Title: offer.Title, Plain: true}
			for _, option := range offer.Options {
				p.Options = append(p.Options, option.Label)
			}
			_, result := ompRecords(t, "one")
			var replacement string
			var replies <-chan string
			r.react = func(key string) bool {
				if key != "Enter" {
					return false
				}
				r.show("v19/ask-gone")
				other, ch := r.Approvals.OpenAsk(t.Context(), p)
				replacement, replies = other.RequestID, ch
				r.waitAsk(t, func(id string, ask *harness.QuestionBody) bool {
					return id == "ask-call_1" && ask != nil && ask.RequestID == replacement
				})
				r.write(t, result, "one", "call_1")
				// Let the agent's record arrive before the key driver
				// returns. phoneReturned then settles it synchronously.
				r.SettleUntil(10*time.Second, func(st enginetest.State) bool {
					for _, it := range st.Items {
						if it.ID == "ask-call_1" && it.Question != nil && len(it.Question.Answered) > 0 {
							return true
						}
					}
					return false
				})
				return true
			}
			if from == "phone" {
				if got := r.phone(t, "color", "Green"); got.Result != harness.ResultApplied {
					t.Fatalf("phone answer %+v", got)
				}
			} else {
				got := r.submit(t, "k1", ompAnswer(q, "color", "Green"))
				for deadline := time.Now().Add(10 * time.Second); got.State == "accepted" && time.Now().Before(deadline); {
					time.Sleep(20 * time.Millisecond)
					got, _ = r.db.ReadReceipt(t.Context(), "k1")
				}
				wantState(t, got, "settled", "closed_unknown")
			}
			if _, ok := r.Approvals.Waiting(replacement); !ok {
				end, _ := r.Approvals.Ended(replacement)
				t.Fatalf("the earlier answer closed the replacement as %q", end.Resolution)
			}
			r.answerReplacement(t, from, replacement, replies)
			r.wantKeys(t, "Down", "Space", "Tab", "BTab", "BTab", "Tab", "Enter")
		})
	}
}

// A pending approval must be visible in its own right on both surfaces.
// Answer Red this time to distinguish the reply from OMP's earlier Green.
func (r *ompRig) answerReplacement(t *testing.T, from, id string, replies <-chan string) {
	t.Helper()
	// The record has already arrived. Waiting reads the same engine
	// directly, so it must see the separate ask now.
	w, ok := r.Engine.Waiting(r.ID)
	if !ok || slices.Contains(w.Linked, id) || !slices.ContainsFunc(w.Requests, func(q engine.WaitingRequest) bool {
		return q.ID == id && q.Approval != nil && q.Approval.RequestID == id
	}) {
		t.Fatal("the recorded question still hides the replacement")
	}
	r.SettleUntil(10*time.Second, func(st enginetest.State) bool {
		visible := slices.ContainsFunc(st.Items, func(it harness.Item) bool {
			a := it.Approval
			return a != nil && a.RequestID == id && a.Owner == "" && a.Resolved == ""
		})
		return visible && slices.ContainsFunc(st.Mission.Sections, func(section harness.Section) bool {
			return section.Kind == harness.SectionNeeds && slices.ContainsFunc(section.Rows, func(row harness.Row) bool {
				return row.ID == id && row.Open != nil && row.Open.Kind == harness.OpenApproval && row.Open.Ref == id
			})
		})
	})
	next := r.replacementRequest(t, id)
	// Desktop acknowledgement waits for the asker to take the reply.
	took := make(chan string, 1)
	go func() {
		select {
		case answer := <-replies:
			took <- answer
		case <-t.Context().Done():
		}
	}()
	if from == "phone" {
		if err := r.Answer(id, "option:1"); err != nil {
			t.Fatal(err)
		}
	} else {
		wantState(t, r.submit(t, "k2", ompAnswer(next, "", "1")), "applied", "")
	}
	select {
	case got := <-took:
		if got != "Red" {
			t.Fatalf("replacement received %q, want Red", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("replacement did not receive the answer")
	}
}

// Follow the replacement's native id to the live request in the snapshot.
// Unlike an OMP question it must stand alone, with no link or form.
func (r *ompRig) replacementRequest(t *testing.T, id string) *workspace.Request {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if err := r.term.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		open, err := r.db.OpenRequests(t.Context(), r.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(open) != 1 || open[0].Native != id || open[0].Linked != "" {
			continue
		}
		page, err := r.db.Snapshot(t.Context(), store.SnapshotRequest{Forms: true})
		if err != nil {
			t.Fatal(err)
		}
		var next *workspace.Request
		var canAnswer bool
		for _, item := range page.Items {
			switch x := item.(type) {
			case *workspace.Conversation:
				if x.ID == open[0].ConversationID {
					canAnswer = slices.Contains(x.Actions, "answer")
				}
			case *workspace.Request:
				if x.ID == open[0].ID && x.State == "open" && x.ResponseMode == "live" && x.Form == nil {
					next = x
				}
			}
		}
		if canAnswer && next != nil && len(next.Choices) > 0 && next.Choices[0].ID == "1" && next.Choices[0].Label == "Red" {
			return next
		}
	}
	t.Fatal("the replacement was not offered for an answer in the workspace")
	return nil
}
