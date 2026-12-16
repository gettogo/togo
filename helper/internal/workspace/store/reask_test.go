package store

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// askedItem is q1's message, its item asked at at.
func askedItem(at time.Time) Reading {
	it := &harness.Item{ID: "q1", Kind: harness.KindQuestion, At: at, Question: &harness.QuestionBody{
		Questions: []harness.Question{{ID: "0", Prompt: "Run the tests?"}}}}
	return Reading{Messages: []SourceMessage{{Key: "m-q1", Author: "agent", State: "complete", RunNative: "u1", RequestNative: "q1", Item: it}}}
}

// The agent asks the same again under the same id, as Codex does with its
// request numbers in a new app-server, after the store has caught up: the
// request takes a new revision, so an answer given to the earlier ask is
// refused as changed and never reaches the new one. The same ask read again
// changes nothing.
func TestTheSameAskAskedAgainIsANewRevision(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	first := time.Unix(1000, 0)
	f.read(t, 1, askedItem(first))
	before := requestRecord(t, s, q).Rev
	f.read(t, 1, askedItem(first))
	if again := requestRecord(t, s, q).Rev; again != before {
		t.Fatalf("the same ask read again moved the revision %s -> %s", before, again)
	}
	f.read(t, 1, askedItem(first.Add(time.Minute)))
	if after := requestRecord(t, s, q).Rev; after == before {
		t.Fatalf("the ask asked again kept revision %s", before)
	}
	r := must[Receipt](t)(s.Accept(ctx, "phone", "k1", Answer{ConversationID: "c1", Generation: "g1", RunID: requestRecord(t, s, q).RunID,
		RequestID: q, RequestRev: before, ChoiceID: "once"}))
	if r.State != "refused" || r.Reason != reasonConflict {
		t.Fatalf("answer to the earlier ask %+v", r)
	}
}

// An answer already sent to the earlier ask is not credited to the new one.
func TestAnAnswerSentBeforeTheSameAskAgainIsStale(t *testing.T) {
	s, f, _ := sentAnswer(t, "once")
	f.read(t, 1, askedItem(time.Unix(1000, 0)))
	f.read(t, 1, askedItem(time.Unix(2000, 0)))
	wantReceipt(t, s, "k3", "uncertain", "delivery_unknown")
	f.read(t, 10, ack(f, "once"))
	wantReceipt(t, s, "k3", "uncertain", "delivery_unknown")
}
