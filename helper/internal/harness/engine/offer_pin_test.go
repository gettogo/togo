package engine

import (
	"context"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/spec"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A permission can be answered as soon as its item appears. The phone
// offer reserved for it may finish opening while the reply is saved.
func TestOpenCodeAnswerSurvivesOnlyItsOwnFirstLink(t *testing.T) {
	e := New(Config{Log: &Log{NewEpoch: func() string { return "epoch" }}})
	t.Cleanup(e.Stop)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := newSess(ctx, cancel, e, session.Session{ID: "s_link"})
	s.ad = &adapter{Adapter: &spec.Adapter{Adapter: "opencode2", Actions: map[string]spec.Action{harness.ActionAnswer: {}}}, origin: "built-in"}
	s.mission = newMission(s.missionCaps())
	it := question("per_1~ses_1", asked, false)
	s.mu.Lock()
	s.publishLocked([]harness.Item{it}, nil)
	s.needs.offers = map[string]*offerReservation{it.ID: {token: "first"}}
	s.mu.Unlock()
	before := e.questionPrint(s, it.ID)
	s.answered = map[string]sentAnswer{it.ID: {print: before, at: e.cfg.Now()}}
	s.mu.Lock()
	owner := s.ownerLocked(wire.Approval{OfferID: "first", RequestID: "rq_first"})
	s.mu.Unlock()
	linked, ok := e.log.Get(s.id, it.ID)
	if !ok || owner != it.ID || linked.Question.RequestID != "rq_first" {
		t.Fatal("the original offer was not linked")
	}
	if before == "" || e.questionPrint(s, it.ID) != before || !e.answeredHere(s, it.ID) {
		t.Fatal("the first link lost the pin or allowed a second answer")
	}
	for name, change := range map[string]func(*harness.Item){
		"question":    func(q *harness.Item) { q.Question.Questions[0].Prompt = "Delete?" },
		"time":        func(q *harness.Item) { q.At = q.At.Add(time.Second) },
		"replacement": func(q *harness.Item) { q.Question.RequestID = "rq_second" },
		"withdrawal":  func(q *harness.Item) { q.Question.RequestID = "" },
	} {
		other := harness.Clone(linked)
		change(&other)
		e.log.Append(s.id, []harness.Item{other})
		if e.questionPrint(s, it.ID) == before {
			t.Errorf("%s preserved the pin", name)
		}
	}
	e.log.Append(s.id, []harness.Item{it})
	s.needs.offers[it.ID] = &offerReservation{token: "second"}
	if e.questionPrint(s, it.ID) == before {
		t.Error("a new reservation inherited the answer")
	}
}
