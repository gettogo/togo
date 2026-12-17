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

// A request open before the helper knew about occurrence markers remains
// open and answerable on upgrade. Only reusing a closed number requires
// positive evidence of a new call, never the time a reader puts on it.
func TestOpenRequestWithoutOccurrenceSurvivesUpgradeButClockCannotReopenIt(t *testing.T) {
	f, ask, in := newForm(t)
	f.read(t, 1, askedItem(time1))
	f.s = reopen(t, f.s)
	recovered(t, f.s)
	f.read(t, 1, Reading{Requests: []RequestUpdate{ask}})
	row := requestRecord(t, f.s, in.RequestID)
	if row.State != "open" {
		t.Fatal("unmarked request lost")
	}
	in.RequestRev = row.Rev
	submitForm(t, f, in, true)
	f.read(t, 1, closure("answered", "answered", ""))
	for _, at := range []time.Time{time1.Add(-time.Second), time1, time1.Add(time.Second), time1} {
		r := askedItem(at)
		r.Requests = []RequestUpdate{ask}
		f.read(t, 1, r)
		if requestRecord(t, f.s, in.RequestID).State != "answered" {
			t.Fatal("clock change reopened a closed request")
		}
	}
}

func TestNewLiveCallUnderOneIDReplacesOnlyThePriorOccurrence(t *testing.T) {
	f, ask, in := newForm(t)
	read := func(token, state string) {
		u := ask
		u.Occurrence, u.State = token, state
		r := askedItem(time1)
		r.Messages[0].Item.Question.Occurrence = token
		r.Requests = []RequestUpdate{u}
		f.read(t, 1, r)
	}
	read("a", "open")
	in.RequestRev = requestRecord(t, f.s, in.RequestID).Rev
	submitForm(t, f, in, true)
	read("b", "open")
	wantReceipt(t, f.s, "submit", "uncertain", "delivery_unknown")
	b := requestRecord(t, f.s, in.RequestID)
	if b.State != "open" || b.Rev == in.RequestRev {
		t.Fatal("reused number stayed claimed")
	}
	f.s = reopen(t, f.s)
	recovered(t, f.s)
	read("a", "open")
	read("a", "answered")
	open := must[[]OpenRequest](t)(f.s.OpenRequests(ctx, "session"))
	if len(open) != 1 || open[0].Occurrence != "b" {
		t.Fatal("retired call displaced its successor")
	}
	read("b", "answered")
	read("b", "open")
	if requestRecord(t, f.s, in.RequestID).State != "answered" {
		t.Fatal("same call reopened")
	}
	read("c", "open")
	if requestRecord(t, f.s, in.RequestID).State != "open" {
		t.Fatal("fresh call lost")
	}
}
