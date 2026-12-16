package store

import (
	"path/filepath"
	"testing"
)

// A copy taken after a send was claimed and typed, but before its proof,
// put back by hand, must not let that send go again.
func TestAFilePutBackFromBeforeADispatchGetsANewEpoch(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	send(t, s, "k1", "go")
	backup := filepath.Join(t.TempDir(), "copy.db")
	must[struct{}](t)(struct{}{}, s.Backup(ctx, backup))
	e := effectOf(t, s, "k1")
	if !claim(t, s, e, f, "go").Claimed {
		t.Fatal("not claimed")
	}
	must[struct{}](t)(struct{}{}, s.RecordDispatch(ctx, e, Sent))
	epoch, opts := s.Epoch(), s.opts
	s.Close()
	putBack(t, backup, filepath.Join(opts.Dir, dbName))
	s2 := must[*Store](t)(Open(ctx, opts))
	defer s2.Close()
	recovered(t, s2)
	if s2.Epoch() == epoch {
		t.Fatal("a file from before a dispatch kept its epoch")
	}
	if work := must[[]Work](t)(s2.Select(ctx, 10)); len(work) != 0 {
		t.Fatalf("a send that was typed is selectable again: %+v", work)
	}
}

// An answer claimed for one revision of a question can never be applied to
// a changed question, whatever choice later shows up.
func TestAnAnswerClaimedBeforeTheQuestionChangedIsNeverApplied(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	answer(t, s, "k3", q, "once")
	claim(t, s, effectOf(t, s, "k3"), f, "q1")
	s.RecordDispatch(ctx, effectOf(t, s, "k3"), Sent)
	f.read(t, 1, Reading{Requests: []RequestUpdate{{RunNative: "u1", Native: "q1", Question: "Delete everything?",
		ResponseMode: "live", State: "open", Action: actionFor(), Choices: choicesFor()}}})
	if st, _ := receipt(t, s, "k3"); st != "uncertain" {
		t.Fatalf("answer to the old question: %s", st)
	}
	if state, owner := requestState(t, s, q); state != "open" || owner != "" {
		t.Fatalf("changed question %s by %q", state, owner)
	}
	f.read(t, 10, Reading{
		Requests: []RequestUpdate{{RunNative: "u1", Native: "q1", State: "answered", ChoiceID: "once", Position: f.pos + 3}},
		Evidence: []Evidence{{Correlation: "q1", Position: f.pos + 4, RunNative: "u1", RequestNative: "q1", ChoiceID: "once"}},
	})
	if st, _ := receipt(t, s, "k3"); st == "applied" {
		t.Fatal("an answer to the old question was applied to the new one")
	}
}

func nowSend(t *testing.T, s *Store, id string) Receipt {
	t.Helper()
	return must[Receipt](t)(s.Accept(ctx, "phone", id, Send{ConversationID: "c1", Generation: "g1", Mode: "now", Content: &Content{Text: id}}))
}

// A "now" send goes at the next selection of its conversation or never.
func TestANowSendIsNeverKeptForALaterSelection(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	if r := nowSend(t, s, "n1"); r.State != "accepted" {
		t.Fatalf("first now send %+v", r)
	}
	if r := nowSend(t, s, "n2"); r.State != "refused" || r.Reason != "busy" {
		t.Fatalf("second now send while the first waits %+v", r)
	}
	f.read(t, 0, Reading{Conversation: &ConversationUpdate{Availability: "offline"}})
	if st, reason := receipt(t, s, "n1"); st != "withdrawn" || reason != "offline" {
		t.Fatalf("now send when the agent went offline: %s %s", st, reason)
	}
	if r := nowSend(t, s, "n3"); r.State != "refused" || r.Reason != notOfferedOffline {
		t.Fatalf("now send to an offline agent %+v", r)
	}
	f.read(t, 0, Reading{Conversation: &ConversationUpdate{Availability: "online"}})
	if work := must[[]Work](t)(s.Select(ctx, 10)); len(work) != 0 {
		t.Fatalf("a now send came back: %+v", work)
	}
	// Other work claimed in the conversation first withdraws a waiting now send.
	run, runRev := startRun(t, f)
	nowSend(t, s, "n4")
	must[Receipt](t)(s.Accept(ctx, "phone", "x1", Stop{ConversationID: "c1", Generation: "g1", RunID: run, RunRev: runRev}))
	claim(t, s, effectOf(t, s, "x1"), f, "stop")
	if st, reason := receipt(t, s, "n4"); st != "withdrawn" || reason != "busy" {
		t.Fatalf("now send behind a claimed stop: %s %s", st, reason)
	}
}
