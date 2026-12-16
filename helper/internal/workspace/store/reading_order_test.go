package store

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// part is one thing a reading can carry, added to a reading at the source
// position base.
type part struct {
	name string
	add  func(r *Reading, base int64)
}

var readingParts = []part{
	{"run u2 starts", func(r *Reading, _ int64) {
		r.Runs = append(r.Runs, RunUpdate{Native: "u2", Phase: "running", StartedAt: time2})
	}},
	{"run u1 ends", func(r *Reading, _ int64) {
		r.Runs = append(r.Runs, RunUpdate{Native: "u1", Phase: "completed", StartedAt: time1, EndedAt: time2})
	}},
	{"run u1 reported running", func(r *Reading, _ int64) {
		r.Runs = append(r.Runs, RunUpdate{Native: "u1", Phase: "running", StartedAt: time1})
	}},
	{"q2 opens on u1", func(r *Reading, _ int64) {
		r.Requests = append(r.Requests, RequestUpdate{RunNative: "u1", Native: "q2", Question: "Two?", ResponseMode: "live",
			State: "open", Action: actionFor(), Choices: choicesFor()})
	}},
	{"q1 moves to a run of its own", func(r *Reading, _ int64) {
		r.Runs = append(r.Runs, RunUpdate{Native: "q1-run", Phase: "waiting", StartedAt: time2})
		r.Requests = append(r.Requests, RequestUpdate{RunNative: "q1-run", MovedFrom: "u1", Native: "q1", Question: "Run the tests?",
			ResponseMode: "live", State: "open", Action: actionFor(), Choices: choicesFor()})
	}},
	{"q1 changes", func(r *Reading, _ int64) {
		r.Requests = append(r.Requests, RequestUpdate{RunNative: "u1", Native: "q1", Question: "Changed?", ResponseMode: "live",
			State: "open", Action: actionFor(), Choices: choicesFor()})
	}},
	{"q1 answered with ours", func(r *Reading, base int64) {
		r.Requests = append(r.Requests, RequestUpdate{RunNative: "u1", Native: "q1", State: "answered", ChoiceID: "once", Position: base + 3})
	}},
	{"q1 answered otherwise", func(r *Reading, base int64) {
		r.Requests = append(r.Requests, RequestUpdate{RunNative: "u1", Native: "q1", State: "answered", ChoiceID: "deny", Position: base + 4})
	}},
	{"q1 cancelled", func(r *Reading, _ int64) {
		r.Requests = append(r.Requests, RequestUpdate{RunNative: "u1", Native: "q1", State: "cancelled"})
	}},
	{"reply to q1", func(r *Reading, base int64) {
		r.Evidence = append(r.Evidence, Evidence{Correlation: "ans", Position: base + 5, RunNative: "u1", RequestNative: "q1", ChoiceID: "once"})
	}},
	{"a message", func(r *Reading, _ int64) {
		r.Messages = append(r.Messages, SourceMessage{Key: "m1", Author: "agent", State: "complete", Body: "hi", RunNative: "u1", RequestNative: "q1"})
	}},
	{"named for the first time", func(r *Reading, _ int64) {
		r.Conversation = conversationPart(r)
		r.Conversation.Native = "real"
	}},
	{"named like the older conversation", func(r *Reading, _ int64) {
		r.Conversation = conversationPart(r)
		r.Conversation.Native = "old"
	}},
	{"named like a live conversation", func(r *Reading, _ int64) {
		r.Conversation = conversationPart(r)
		r.Conversation.Native = "busy"
	}},
	{"agent offline", func(r *Reading, _ int64) {
		r.Conversation = conversationPart(r)
		r.Conversation.Availability = "offline"
	}},
	{"new generation", func(r *Reading, _ int64) {
		r.Conversation = conversationPart(r)
		r.Conversation.Generation = "g2"
	}},
}

func conversationPart(r *Reading) *ConversationUpdate {
	if r.Conversation == nil {
		return &ConversationUpdate{}
	}
	return r.Conversation
}

// orderBase is a conversation with run u1 asking q1, our answer to it sent,
// and a prompt waiting behind it.
func orderBase(t *testing.T) (*Store, *feed) {
	s, _ := openTest(t)
	recovered(t, s)
	named(t, s, "c0", "old", "g0")
	liveWithQuestion(t, s, "c9", "g9", "busy")
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	answer(t, s, "a1", q, "once")
	claim(t, s, effectOf(t, s, "a1"), f, "ans")
	s.RecordDispatch(ctx, effectOf(t, s, "a1"), Sent)
	send(t, s, "k1", "later")
	return s, f
}

// summary describes the outcome by natural keys, so two stores that ended
// in the same state compare equal.
func summary(t *testing.T, s *Store) string {
	t.Helper()
	var lines []string
	add := func(query string) {
		rows, err := s.read.Query(query)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var a, b string
			rows.Scan(&a, &b)
			lines = append(lines, a+"="+b)
		}
	}
	add(`SELECT 'run ' || native || ' ' || generation, CASE WHEN ended_at = 0 THEN 'running' ELSE 'ended' END FROM run`)
	add(`SELECT 'request ' || r.native || ' of ' || u.native, r.state || ' ' || r.command FROM request r JOIN run u ON u.id = r.run`)
	add(`SELECT 'receipt ' || id, state || ' ' || reason FROM command`)
	add(`SELECT 'conversation ' || id, availability || ' ' || generation || ' ' || native || ' ' || superseded_by || ' ' ||
		COALESCE((SELECT native FROM run WHERE id = active_run), '') FROM conversation`)
	add(`SELECT 'messages', COUNT(*) FROM message`)
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

// invariants must hold after any reading.
func invariants(t *testing.T, s *Store, label string) {
	t.Helper()
	var bad int
	s.read.QueryRow(`SELECT COUNT(*) FROM request r JOIN run u ON u.id = r.run JOIN conversation c ON c.id = r.conversation
		WHERE r.state IN ` + pendingRequest + ` AND (u.ended_at <> 0 OR r.generation <> c.generation)`).Scan(&bad)
	if bad > 0 {
		t.Errorf("%s: %d requests pending on a run that has ended", label, bad)
	}
	s.read.QueryRow(`SELECT COUNT(*) FROM conversation c JOIN run u ON u.id = c.active_run
		WHERE u.ended_at <> 0 OR u.generation <> c.generation`).Scan(&bad)
	if bad > 0 {
		t.Errorf("%s: the active run has ended", label)
	}
	s.read.QueryRow(`SELECT COUNT(*) FROM command c JOIN effect e ON e.command = c.id WHERE NOT (
		(e.state IN ('queued', 'claimed') AND c.state IN ('accepted', 'uncertain')) OR e.state = c.state)`).Scan(&bad)
	if bad > 0 {
		t.Errorf("%s: %d receipts disagree with their effects", label, bad)
	}
}

// One reading is one observation: the order of its parts does not change
// the outcome, and no outcome breaks the invariants. Every pair of parts is
// tried in both orders.
func TestTheOrderOfAReadingsPartsDoesNotMatter(t *testing.T) {
	for i, a := range readingParts {
		for _, b := range readingParts[i+1:] {
			if a.name == b.name || (strings.HasPrefix(a.name, "named") && strings.HasPrefix(b.name, "named")) {
				// One conversation takes one name; two are a fault of the source.
				continue
			}
			var outcomes []string
			for _, order := range [][2]part{{a, b}, {b, a}} {
				label := fmt.Sprintf("%s, then %s", order[0].name, order[1].name)
				s, f := orderBase(t)
				r := Reading{}
				for _, p := range order {
					p.add(&r, f.pos)
				}
				if err := f.try(10, r); err != nil {
					t.Fatalf("%s: %v", label, err)
				}
				invariants(t, s, label)
				outcomes = append(outcomes, summary(t, s))
				s.Close()
			}
			if outcomes[0] != outcomes[1] {
				t.Errorf("%s with %s depends on their order:\n%s\n---\n%s", a.name, b.name, outcomes[0], outcomes[1])
			}
			// The same parts in two readings, one after the other.
			for _, order := range [][2]part{{a, b}, {b, a}} {
				label := fmt.Sprintf("%s, then in another reading %s", order[0].name, order[1].name)
				s, f := orderBase(t)
				for _, p := range order {
					r := Reading{}
					p.add(&r, f.pos)
					if err := f.try(10, r); err != nil {
						t.Fatalf("%s: %v", label, err)
					}
				}
				invariants(t, s, label)
				s.Close()
			}
		}
	}
}

// The reply that proves our answer is not lost when the same reading ends
// the run, whatever the order.
func TestAReplyInTheReadingThatEndsTheRunStillCounts(t *testing.T) {
	s, f := orderBase(t)
	f.read(t, 10, Reading{
		Runs:     []RunUpdate{{Native: "u1", Phase: "completed", StartedAt: time1, EndedAt: time2}},
		Evidence: []Evidence{{Correlation: "ans", Position: f.pos + 2, RunNative: "u1", RequestNative: "q1", ChoiceID: "once"}},
	})
	if st, _ := receipt(t, s, "a1"); st != "applied" {
		t.Fatalf("answer proven as its run ended: %s", st)
	}
}

func TestARunThatEndedNeverRunsAgain(t *testing.T) {
	s, f := orderBase(t)
	f.read(t, 1, Reading{Runs: []RunUpdate{{Native: "u1", Phase: "completed", StartedAt: time1, EndedAt: time2}}})
	f.read(t, 1, Reading{Runs: []RunUpdate{{Native: "u1", Phase: "running", StartedAt: time1}}})
	var active string
	var ended int64
	s.read.QueryRow(`SELECT active_run, (SELECT ended_at FROM run WHERE native = 'u1') FROM conversation`).Scan(&active, &ended)
	if active != "" || ended == 0 {
		t.Fatalf("a late report revived the run: active %q, ended %d", active, ended)
	}
}

// A fast hook can open and expire before the worker writes anything.
// The run ending in that same reading only cancels what is left open.
func TestARequestFirstSeenAsItsRunEndsKeepsItsOutcome(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	open := func(id string) RequestUpdate {
		return RequestUpdate{RunNative: "u1", Native: id, State: "open", ResponseMode: "live",
			Question: "Run tests?", Action: actionFor(), Choices: choicesFor()}
	}
	f.read(t, 1, Reading{
		Runs: []RunUpdate{{Native: "u1", Phase: "completed", StartedAt: time1, EndedAt: time2}},
		Requests: []RequestUpdate{
			open("q1"), {RunNative: "u1", Native: "q1", State: "expired"},
			open("q2"), {RunNative: "u1", Native: "q2", State: "answered", ChoiceID: "once"},
			open("q3"),
		},
	})
	// A later opening on the already ended run stays cancelled too.
	f.read(t, 1, Reading{Requests: []RequestUpdate{open("q4")}})
	for id, want := range map[string]string{"q1": "expired", "q2": "answered", "q3": "cancelled", "q4": "cancelled"} {
		var state string
		if err := s.read.QueryRow(`SELECT state FROM request WHERE native = ?`, id).Scan(&state); err != nil {
			t.Fatal(err)
		}
		if state != want {
			t.Errorf("%s: got %s, want %s", id, state, want)
		}
	}
}
