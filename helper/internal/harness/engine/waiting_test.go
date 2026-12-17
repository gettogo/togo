package engine

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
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

// Waiting hands out copies that lose nothing: the exact command, file and
// change an approval is answered by are never sent to a client, so they
// are easily left behind, and without them the approval cannot be answered.
func TestWaitingKeepsWhatIsNeverSent(t *testing.T) {
	t.Parallel()
	const id = "s_wait02"
	session, snippet := id, "$ touch a.txt"
	ap := &askingApprovals{}
	command := wire.Approval{RequestID: "rq_1", SessionID: &session, Agent: "claude", Title: "Bash command", Snippet: snippet,
		Subject: &wire.Subject{Kind: wire.SubjectCommand, Text: "touch a.txt"}, Options: []wire.Option{{N: 1, Label: "Yes"}},
		Command: "touch a.txt", CreatedAt: time.Unix(1, 0)}
	edit := wire.Approval{RequestID: "rq_2", SessionID: &session, Agent: "claude", Title: "Edit file",
		Path: "/w/a.go", Change: "-a\n+b", CreatedAt: time.Unix(2, 0)}
	ap.pending = []wire.Approval{command, edit}
	e, s := questionEngine(t, id, ap)
	ask := permission("Allow shell: npm test", nil)
	ask.Question.UnrecordedTime = true
	s.mu.Lock()
	s.publishLocked([]harness.Item{ask}, nil)
	s.mu.Unlock()
	w, ok := e.Waiting(id)
	if !ok {
		t.Fatal("the session is not known")
	}
	got := map[string]WaitingRequest{}
	for _, r := range w.Requests {
		got[r.ID] = r
	}
	for _, want := range []wire.Approval{command, edit} {
		if a := got[want.RequestID].Approval; a == nil || !reflect.DeepEqual(*a, want) {
			t.Errorf("approval %s came out as %+v, want %+v", want.RequestID, a, want)
		}
	}
	q := got["per_1~ses_1"].Item.Question
	if q == nil || q.Approve != "once" || q.Deny != "reject" || !q.UnrecordedTime {
		t.Fatalf("the question came out as %+v", q)
	}
	// Changing the copy changes nothing the engine or the store holds.
	q.Questions[0].Options[0].Label = "changed"
	got["rq_1"].Approval.Options[0].Label = "changed"
	if it, _ := e.log.Get(id, "per_1~ses_1"); it.Question.Questions[0].Options[0].Label != "Allow once" || command.Options[0].Label != "Yes" {
		t.Fatal("the copy shares what it points to")
	}
}
