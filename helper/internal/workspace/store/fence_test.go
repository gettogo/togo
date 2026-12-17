package store

import (
	"slices"
	"testing"
)

// Each run and request keeps the session and start it was first recorded
// for. FenceOf finds what a session ran and asked under earlier starts,
// compares starts only within that session, takes rows from before starts
// were recorded as start 0 of the conversation's session, and finds a run
// written again under a new process with the start it was written for.
func TestFenceOfComparesStartsWithinASession(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	if err := s.RecordReading(ctx, Reading{ConversationID: "c1", Conversation: &ConversationUpdate{ProjectID: "p", Title: "c1",
		Agent: "codex", Route: "terminal", Generation: "g1", Availability: "online", SessionID: "s1"}}); err != nil {
		t.Fatal(err)
	}
	f := newFeed(s, "c1")
	f.read(t, 1, Reading{
		Runs: []RunUpdate{{Native: "old", Phase: "running", StartedAt: time1},
			{Native: "one", Phase: "running", StartedAt: time1, Session: "s1", Start: 1},
			{Native: "elsewhere", Phase: "running", StartedAt: time1, Session: "s9", Start: 1}},
		Requests: []RequestUpdate{{RunNative: "one", Native: "q1", Occurrence: "o1", Question: "Go?", ResponseMode: "live",
			State: "open", Action: actionFor(), Choices: choicesFor(), Session: "s1", Start: 1}},
	})
	// Start 2 reads start 1's turn again under its own process: written
	// with start 1, as the fence names it, beside a turn of its own.
	f.read(t, 1, Reading{Conversation: &ConversationUpdate{Generation: "g2"}, Runs: []RunUpdate{
		{Native: "one", Phase: "stopped", Reason: "exited", StartedAt: time1, EndedAt: time2, Session: "s1", Start: 1},
		{Native: "two", Phase: "running", StartedAt: time2, Session: "s1", Start: 2}}})

	runs, reqs, err := s.FenceOf(ctx, "c1", "s1", 2)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range runs {
		names = append(names, r.Native)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"old", "one", "one"}) {
		t.Fatalf("fenced runs %v, want the row from before starts and start 1's in both processes", names)
	}
	if len(reqs) != 1 || reqs[0].Native != "q1" || reqs[0].Occurrence != "o1" || reqs[0].Run != "one" || reqs[0].Start != 1 {
		t.Fatalf("fenced requests %+v", reqs)
	}
	if runs, _, err := s.FenceOf(ctx, "c1", "s9", 2); err != nil || len(runs) != 1 || runs[0].Native != "elsewhere" {
		t.Fatalf("another session's starts compare on their own: %+v %v", runs, err)
	}
	if runs, reqs, err := s.FenceOf(ctx, "c1", "s1", 1); err != nil || len(runs) != 1 || runs[0].Native != "old" || len(reqs) != 0 {
		t.Fatalf("under start 1 only the row from before starts: %+v %+v %v", runs, reqs, err)
	}
}
