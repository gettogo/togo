package store

import "testing"

func storedTitle(t *testing.T, s *Store, id string) (title, from string) {
	t.Helper()
	if err := s.db.QueryRow(`SELECT title, title_source FROM conversation WHERE id = ?`, id).Scan(&title, &from); err != nil {
		t.Fatal(err)
	}
	return title, from
}

func titled(t *testing.T, s *Store, id, title, from string) {
	t.Helper()
	err := s.RecordReading(ctx, Reading{ConversationID: id, Conversation: &ConversationUpdate{
		ProjectID: "p", Title: title, TitleFrom: from, Agent: "omp", Route: "terminal", Generation: "g1", Availability: "online"}})
	if err != nil {
		t.Fatal(err)
	}
}

// Each step is a title a source reports, in order, and the title the
// conversation shows after it.
func TestTitleOrder(t *testing.T) {
	type step struct{ title, from, want string }
	for _, c := range []struct {
		name  string
		steps []step
	}{
		{"default only", []step{{"OMP", "", "OMP"}, {"OMP", "", "OMP"}}},
		{"subject over default", []step{{"OMP", "", "OMP"}, {"Fix the parser", TitlePrompt, "Fix the parser"}, {"OMP", "", "Fix the parser"}}},
		{"subject set once", []step{{"Fix the parser", TitlePrompt, "Fix the parser"}, {"Add a flag", TitlePrompt, "Fix the parser"}}},
		{"agent over subject", []step{{"Fix the parser", TitlePrompt, "Fix the parser"}, {"Parser test fix", TitleAgent, "Parser test fix"},
			{"Fix the parser", TitlePrompt, "Parser test fix"}}},
		{"agent changes", []step{{"Parser", TitleAgent, "Parser"}, {"Parser and lexer", TitleAgent, "Parser and lexer"}}},
		{"name before", []step{{"api", TitleGiven, "api"}, {"Parser", TitleAgent, "api"}, {"Fix it", TitlePrompt, "api"}, {"OMP", "", "api"}}},
		{"name after", []step{{"Fix it", TitlePrompt, "Fix it"}, {"Parser", TitleAgent, "Parser"}, {"api", TitleGiven, "api"},
			{"Parser 2", TitleAgent, "api"}}},
		{"name renamed", []step{{"api", TitleGiven, "api"}, {"api server", TitleGiven, "api server"}}},
		{"name that reads like the default", []step{{"OMP", TitleGiven, "OMP"}, {"Fix it", TitlePrompt, "OMP"}}},
		{"empty keeps", []step{{"Fix it", TitlePrompt, "Fix it"}, {"", TitleAgent, "Fix it"}, {"", "", "Fix it"}}},
		{"late agent title", []step{{"OMP", "", "OMP"}, {"Fix it", TitlePrompt, "Fix it"}, {"Fix it", TitlePrompt, "Fix it"},
			{"Parser fix", TitleAgent, "Parser fix"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := openTest(t)
			for i, st := range c.steps {
				titled(t, s, "c1", st.title, st.from)
				if got, _ := storedTitle(t, s, "c1"); got != st.want {
					t.Fatalf("step %d (%q from %q): title %q, want %q", i, st.title, st.from, got, st.want)
				}
			}
		})
	}
}

// What a title came from outlives the process: a reopened store keeps a
// subject against the default and a later prompt.
func TestTitleSourceAfterReopen(t *testing.T) {
	s, _ := openTest(t)
	titled(t, s, "c1", "Fix the parser", TitlePrompt)
	s = reopen(t, s)
	titled(t, s, "c1", "OMP", "")
	titled(t, s, "c1", "A later prompt", TitlePrompt)
	if got, from := storedTitle(t, s, "c1"); got != "Fix the parser" || from != TitlePrompt {
		t.Fatalf("after reopening: %q from %q", got, from)
	}
}

// The same title again changes nothing: no new revision for the list.
func TestSameTitleKeepsRevision(t *testing.T) {
	s, _ := openTest(t)
	titled(t, s, "c1", "Parser", TitleAgent)
	var rev int
	s.db.QueryRow(`SELECT rev FROM conversation WHERE id = 'c1'`).Scan(&rev)
	titled(t, s, "c1", "Parser", TitleAgent)
	titled(t, s, "c1", "Fix it", TitlePrompt)
	var again int
	s.db.QueryRow(`SELECT rev FROM conversation WHERE id = 'c1'`).Scan(&again)
	if again != rev {
		t.Fatalf("revision %d became %d for an unchanged title", rev, again)
	}
}

// The agent taking its title back lets the next kind in; a name a person
// gave stays.
func TestDroppedAgentTitle(t *testing.T) {
	s, _ := openTest(t)
	titled(t, s, "c1", "Parser", TitleAgent)
	drop := func(title, from string) {
		t.Helper()
		err := s.RecordReading(ctx, Reading{ConversationID: "c1", Conversation: &ConversationUpdate{
			ProjectID: "p", Title: title, TitleFrom: from, TitleDropped: true, Agent: "codex", Route: "terminal",
			Generation: "g1", Availability: "online"}})
		if err != nil {
			t.Fatal(err)
		}
	}
	drop("Fix the parser", TitlePrompt)
	if got, from := storedTitle(t, s, "c1"); got != "Fix the parser" || from != TitlePrompt {
		t.Fatalf("after the agent took its title back: %q from %q", got, from)
	}
	titled(t, s, "c1", "api", TitleGiven)
	drop("Fix the parser", TitlePrompt)
	if got, _ := storedTitle(t, s, "c1"); got != "api" {
		t.Fatalf("a dropped agent title moved a given name: %q", got)
	}
}

// When a conversation the agent names again is merged into the one that
// had the name, the higher title of the two is kept.
func TestMergeKeepsTheHigherTitle(t *testing.T) {
	for _, c := range []struct {
		name                         string
		old, oldFrom, live, liveFrom string
		want                         string
	}{
		{"given on the live one", "Codex", "", "api", TitleGiven, "api"},
		{"agent on the old one", "Parser", TitleAgent, "Fix it", TitlePrompt, "Parser"},
		{"subjects keep the first", "Fix the parser", TitlePrompt, "Later ask", TitlePrompt, "Fix the parser"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := openTest(t)
			recordOK(t, s, Reading{ConversationID: "old", Conversation: &ConversationUpdate{
				ProjectID: "p", Title: c.old, TitleFrom: c.oldFrom, Agent: "codex", Route: "terminal", Generation: "g0",
				Availability: "ended", Native: "thread-1"}})
			recordOK(t, s, Reading{ConversationID: "live", Conversation: &ConversationUpdate{
				ProjectID: "p", Title: c.live, TitleFrom: c.liveFrom, Agent: "codex", Route: "terminal", Generation: "g1",
				Availability: "online", Native: "thread-1"}})
			var superseded string
			s.db.QueryRow(`SELECT superseded_by FROM conversation WHERE id = 'live'`).Scan(&superseded)
			if superseded != "old" {
				t.Fatalf("not merged: superseded by %q", superseded)
			}
			if got, _ := storedTitle(t, s, "old"); got != c.want {
				t.Fatalf("title %q, want %q", got, c.want)
			}
		})
	}
}

func recordOK(t *testing.T, s *Store, r Reading) {
	t.Helper()
	if err := s.RecordReading(ctx, r); err != nil {
		t.Fatal(err)
	}
}

// The first prompt's subject is kept beside the title: a later prompt's,
// from the end of a long history, never takes the title of that kind, and
// the agent taking its title back gives the place to the first.
func TestFirstSubjectKeptBesideTheTitle(t *testing.T) {
	s, _ := openTest(t)
	up := func(title, from, subject string, first, dropped bool) {
		t.Helper()
		recordOK(t, s, Reading{ConversationID: "c1", Conversation: &ConversationUpdate{ProjectID: "p", Title: title,
			TitleFrom: from, Subject: subject, SubjectFirst: first, TitleDropped: dropped, Agent: "codex", Route: "terminal",
			Generation: "g1", Availability: "online"}})
	}
	up("Fix the parser", TitlePrompt, "Fix the parser", true, false)
	up("Parser fix", TitleAgent, "", false, false)
	s = reopen(t, s)
	up("And the lexer", TitlePrompt, "And the lexer", false, true)
	if got, from := storedTitle(t, s, "c1"); got != "Fix the parser" || from != TitlePrompt {
		t.Fatalf("after a tail and the title taken back: %q from %q", got, from)
	}
	// With only tails read, the first subject seen stays over restarts; the
	// first prompt's, read from the start, replaces it, and nothing that.
	s2, _ := openTest(t)
	s = s2
	up("Codex", "", "", false, false)
	up("And the lexer", TitlePrompt, "And the lexer", false, false)
	s = reopen(t, s)
	up("One more", TitlePrompt, "One more", false, false)
	if got, _ := storedTitle(t, s, "c1"); got != "And the lexer" {
		t.Fatalf("a later tail moved the subject: %q", got)
	}
	up("Fix the parser", TitlePrompt, "Fix the parser", true, false)
	up("Later", TitlePrompt, "Later", true, false)
	if got, _ := storedTitle(t, s, "c1"); got != "Fix the parser" {
		t.Fatalf("the first subject from the whole history: %q", got)
	}
}

// The live conversation's title is the newer word of its kind, whichever
// of the two wins the merge by age; the agent taking its title back in the
// batch that names the live one clears the winner's old agent title.
func TestMergeTakesTheLiveTitle(t *testing.T) {
	conv := func(s *Store, id, title, from, native, availability string, dropped bool) {
		t.Helper()
		recordOK(t, s, Reading{ConversationID: id, Conversation: &ConversationUpdate{ProjectID: "p", Title: title,
			TitleFrom: from, TitleDropped: dropped, Agent: "codex", Route: "terminal", Generation: "g-" + id,
			Availability: availability, Native: native}})
	}
	// The live one is older: it wins, and keeps its own given name.
	s, _ := openTest(t)
	conv(s, "a", "Current", TitleGiven, "", "online", false)
	conv(s, "b", "Old", TitleGiven, "thread-1", "ended", false)
	conv(s, "a", "Current", TitleGiven, "thread-1", "online", false)
	var superseded string
	s.db.QueryRow(`SELECT superseded_by FROM conversation WHERE id = 'b'`).Scan(&superseded)
	if superseded != "a" {
		t.Fatalf("not merged into the live one: %q", superseded)
	}
	if got, _ := storedTitle(t, s, "a"); got != "Current" {
		t.Fatalf("the older live one: title %q, want Current", got)
	}
	// The live one is younger and the agent took its title back.
	s, _ = openTest(t)
	conv(s, "old", "Parser fix", TitleAgent, "thread-1", "ended", false)
	conv(s, "live", "Fix the parser", TitlePrompt, "thread-1", "online", true)
	if got, from := storedTitle(t, s, "old"); got != "Fix the parser" || from != TitlePrompt {
		t.Fatalf("title taken back on the live one: %q from %q", got, from)
	}
}

// In a merge the first prompt's subject, read from the start, goes before
// one read from a tail, whichever conversation is older.
func TestMergeKeepsTheFirstSubject(t *testing.T) {
	s, _ := openTest(t)
	recordOK(t, s, Reading{ConversationID: "old", Conversation: &ConversationUpdate{ProjectID: "p", Title: "Tail ask",
		TitleFrom: TitlePrompt, Subject: "Tail ask", Agent: "codex", Route: "terminal", Generation: "g0",
		Availability: "ended", Native: "thread-1"}})
	recordOK(t, s, Reading{ConversationID: "live", Conversation: &ConversationUpdate{ProjectID: "p", Title: "First ask",
		TitleFrom: TitlePrompt, Subject: "First ask", SubjectFirst: true, Agent: "codex", Route: "terminal", Generation: "g1",
		Availability: "online", Native: "thread-1"}})
	if got, _ := storedTitle(t, s, "old"); got != "First ask" {
		t.Fatalf("title %q, want the first subject", got)
	}
}
