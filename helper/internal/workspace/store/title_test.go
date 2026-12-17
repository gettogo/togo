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
