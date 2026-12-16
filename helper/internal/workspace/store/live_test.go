package store

import (
	"testing"
)

// liveWithQuestion makes an online conversation whose agent has a question
// open, in its own run and source.
func liveWithQuestion(t *testing.T, s *Store, id, generation, native string) (*feed, string) {
	t.Helper()
	if err := s.RecordReading(ctx, Reading{ConversationID: id, Conversation: &ConversationUpdate{ProjectID: "p",
		Title: id, Agent: "pi", Route: "terminal", Generation: generation, Availability: "online", Native: native,
		Actions: allOffered}}); err != nil {
		t.Fatal(err)
	}
	f := &feed{s: s, conversation: id, name: "chat." + id, file: "shared.jsonl"}
	f.read(t, 1, Reading{
		Runs: []RunUpdate{{Native: "u-" + id, Phase: "waiting", StartedAt: time1}},
		Requests: []RequestUpdate{{RunNative: "u-" + id, Native: "q", Question: "Allow " + id + "?", ResponseMode: "live",
			State: "open", Action: actionFor(), Choices: choicesFor()}},
	})
	var q string
	s.read.QueryRow(`SELECT id FROM request WHERE conversation = ?`, id).Scan(&q)
	return f, q
}

// bothServed checks that neither live conversation lost its agent or its
// open question.
func bothServed(t *testing.T, s *Store, label string, live map[string]string) {
	t.Helper()
	for id, q := range live {
		c := conversationRecord(t, s, id)
		if c.SupersededBy != "" || c.Availability != "online" {
			t.Fatalf("%s: %s lost its agent: %+v", label, id, c)
		}
		if state, _ := requestState(t, s, q); state != "open" {
			t.Fatalf("%s: the question in %s is %s", label, id, state)
		}
	}
}

// Two agents alive on one conversation, in two terminals, each with its
// question open: naming the second never takes the first away, whichever
// is named first, and each keeps its own source of one shared file.
func TestTwoLiveAgentsOnOneNameAreNeverMerged(t *testing.T) {
	for _, order := range [][2]string{{"c1", "c2"}, {"c2", "c1"}} {
		s, _ := openTest(t)
		recovered(t, s)
		f1, q1 := liveWithQuestion(t, s, "c1", "g1", "")
		f2, q2 := liveWithQuestion(t, s, "c2", "g2", "")
		feeds := map[string]*feed{"c1": f1, "c2": f2}
		for _, id := range order {
			feeds[id].read(t, 1, Reading{Conversation: &ConversationUpdate{Native: "real"}})
		}
		bothServed(t, s, order[0]+" named first", map[string]string{"c1": q1, "c2": q2})
		f1.read(t, 3, Reading{})
		f2.read(t, 1, Reading{})
		for id, want := range map[string]int64{"c1": f1.pos, "c2": f2.pos} {
			src := must[[]SourceState](t)(s.Sources(ctx, id))
			if len(src) != 1 || src[0].Position != want {
				t.Fatalf("%s's source of the shared file: %+v, want position %d", id, src, want)
			}
		}
		s.Close()
	}
}

// After a helper restart both agents are read again, either first; both
// stay served.
func TestTwoLiveAgentsSurviveARestartInEitherOrder(t *testing.T) {
	for _, first := range []string{"c1", "c2"} {
		s, _ := openTest(t)
		recovered(t, s)
		f1, q1 := liveWithQuestion(t, s, "c1", "g1", "real")
		f2, q2 := liveWithQuestion(t, s, "c2", "g2", "real")
		s = reopen(t, s)
		recovered(t, s)
		feeds := map[string]*feed{"c1": f1, "c2": f2}
		for _, id := range []string{first, map[string]string{"c1": "c2", "c2": "c1"}[first]} {
			f := feeds[id]
			f.s = s
			f.read(t, 1, Reading{Conversation: &ConversationUpdate{Availability: "online", Native: "real",
				Generation: map[string]string{"c1": "g1", "c2": "g2"}[id]}})
		}
		bothServed(t, s, first+" read first", map[string]string{"c1": q1, "c2": q2})
	}
}

// A conversation taken for over and merged, whose agent then reports
// again, gets a conversation of its own. It takes nothing from the agent
// now serving the name and closes none of its work.
func TestAnAgentReportingAgainAfterAMergeStealsNothing(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	f1, _ := liveWithQuestion(t, s, "c1", "g1", "real")
	f1.read(t, 0, Reading{Conversation: &ConversationUpdate{Availability: "offline"}})
	f2, q2 := liveWithQuestion(t, s, "c2", "g2", "")
	f2.read(t, 1, Reading{Conversation: &ConversationUpdate{Native: "real"}})
	k := must[Receipt](t)(s.Accept(ctx, "phone", "k1", Send{ConversationID: "c1", Generation: "g2", Mode: "queue", Content: &Content{Text: "later"}}))
	if k.State != "accepted" {
		t.Fatalf("queued work in the merged conversation %+v", k)
	}
	// The first agent was only showing another conversation; it comes back.
	f1.read(t, 1, Reading{Conversation: &ConversationUpdate{Availability: "online", Generation: "g1"},
		Runs: []RunUpdate{{Native: "u-again", Phase: "waiting", StartedAt: time2}},
		Requests: []RequestUpdate{{RunNative: "u-again", Native: "q", Question: "Allow c1 again?", ResponseMode: "live",
			State: "open", Action: actionFor(), Choices: choicesFor()}}})
	won := conversationRecord(t, s, "c1")
	if won.Generation != "g2" || won.Availability != "online" {
		t.Fatalf("the returning agent took the conversation: %+v", won)
	}
	if state, _ := requestState(t, s, q2); state != "open" {
		t.Fatalf("the serving agent's question is %s", state)
	}
	if st, _ := receipt(t, s, "k1"); st != "accepted" {
		t.Fatalf("the serving agent's queued work is %s", st)
	}
	var own, state string
	s.read.QueryRow(`SELECT r.conversation, r.state FROM request r JOIN run u ON u.id = r.run WHERE u.native = 'u-again'`).Scan(&own, &state)
	if own == "" || own == "c1" || own == "c2" || state != "open" {
		t.Fatalf("the returning agent's question is %s in %q", state, own)
	}
	if c := conversationRecord(t, s, own); c.Generation != "g1" || c.Availability != "online" {
		t.Fatalf("the returning agent's conversation %+v", c)
	}
	// Later readings from its feed follow it there.
	f1.read(t, 1, Reading{Messages: []SourceMessage{{Key: "m-again", Author: "agent", State: "complete", Body: "back"}}})
	var conv string
	s.read.QueryRow(`SELECT conversation FROM message WHERE source_key = 'm-again'`).Scan(&conv)
	if conv != own {
		t.Fatalf("a later reading of the returning agent went to %q, want %q", conv, own)
	}
}

// The returning agent's status and its transcript come in readings of
// their own, as a terminal reader sends them, in either order. Both follow
// it to its own conversation; neither lands in the one served now.
func TestAReturningAgentsStatusAndTranscriptFollowItInEitherOrder(t *testing.T) {
	for _, statusFirst := range []bool{true, false} {
		s, _ := openTest(t)
		recovered(t, s)
		f1, _ := liveWithQuestion(t, s, "c1", "g1", "real")
		f1.read(t, 0, Reading{Conversation: &ConversationUpdate{Availability: "offline"}})
		f2, _ := liveWithQuestion(t, s, "c2", "g2", "")
		f2.read(t, 1, Reading{Conversation: &ConversationUpdate{Native: "real"}})
		status := func() {
			if err := s.RecordReading(ctx, Reading{ConversationID: "c1",
				Conversation: &ConversationUpdate{Availability: "online", Generation: "g1"}}); err != nil {
				t.Fatal(err)
			}
		}
		transcript := func() {
			f1.read(t, 1, Reading{Messages: []SourceMessage{{Key: "m-again", Author: "agent", State: "complete", Body: "back"}}})
		}
		if statusFirst {
			status()
			transcript()
		} else {
			transcript()
			status()
		}
		var conv string
		s.read.QueryRow(`SELECT conversation FROM message WHERE source_key = 'm-again'`).Scan(&conv)
		if conv == "" || conv == "c1" || conv == "c2" {
			t.Fatalf("status first %v: the returning agent's entry went to %q", statusFirst, conv)
		}
		if c := conversationRecord(t, s, conv); c.Generation != "g1" || c.Availability != "online" {
			t.Fatalf("status first %v: the returning agent's conversation %+v", statusFirst, c)
		}
		if c := conversationRecord(t, s, "c1"); c.Generation != "g2" {
			t.Fatalf("status first %v: the served conversation %+v", statusFirst, c)
		}
		s.Close()
	}
}
