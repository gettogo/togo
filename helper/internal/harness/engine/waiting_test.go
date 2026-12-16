package engine

import (
	"fmt"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// A question still open after its item fell out of the chat's bounded
// log is still waited on: Waiting says so, with the approval that is the
// same prompt linked to it, rather than a complete set without it.
func TestWaitingKeepsAQuestionOlderThanTheLog(t *testing.T) {
	t.Parallel()
	const id = "s_wait01"
	ap := &askingApprovals{}
	e, s := questionEngine(t, id, ap)
	answering(s)
	s.mu.Lock()
	s.publishLocked([]harness.Item{permission("Allow shell: npm test", nil)}, nil)
	s.mu.Unlock()
	waitFor(t, func() bool { _, ids, _, _ := ap.snapshot(); return len(ids) == 1 })
	_, ids, _, _ := ap.snapshot()
	waitFor(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.needs.asked["per_1~ses_1"] == ids[0]
	})
	var filler []harness.Item
	for i := 0; i <= MaxItems; i++ {
		filler = append(filler, harness.Item{ID: fmt.Sprint("later-", i), Kind: harness.KindAssistant, Assistant: &harness.TextBody{Text: "later"}})
	}
	e.log.Append(id, filler)
	if _, kept := e.log.Get(id, "per_1~ses_1"); kept {
		t.Fatal("the question is still in the log")
	}
	w, ok := e.Waiting(id)
	if !ok || len(w.Requests) != 1 || w.Requests[0].ID != "per_1~ses_1" || w.Requests[0].Item.Question == nil ||
		w.Requests[0].Item.Question.Questions[0].Prompt != "Allow shell: npm test" || len(w.Linked) != 1 || w.Linked[0] != ids[0] {
		t.Fatalf("known %v, requests %+v, linked %v", ok, w.Requests, w.Linked)
	}
}
