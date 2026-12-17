package engine

import "testing"

func TestConversationTitle(t *testing.T) {
	for _, c := range []struct {
		state map[string]string
		want  string
	}{
		{map[string]string{}, ""},
		{map[string]string{"title": "Fix the parser test"}, "Fix the parser test"},
		{map[string]string{"session_title": "Parser fix"}, "Parser fix"},
		{map[string]string{"title": "", "session_title": "Parser fix"}, "Parser fix"},
		{map[string]string{"conversation": "c1", "harness_session": "s1"}, ""},
	} {
		if got := ConversationTitle(c.state); got != c.want {
			t.Errorf("ConversationTitle(%v) = %q, want %q", c.state, got, c.want)
		}
	}
}

// A title is news once per conversation: the same title again is not, the
// same title in another conversation is, and nothing is told before the
// conversation is named.
func TestTitleNews(t *testing.T) {
	s := &sess{}
	for i, c := range []struct {
		conv, title string
		want        bool
	}{
		{"", "Fix the parser", false},
		{"c1", "", false},
		{"c1", "Fix the parser", true},
		{"c1", "Fix the parser", false},
		{"c2", "Fix the parser", true},
		{"c2", "Parser and lexer", true},
		{"c1", "Parser and lexer", true},
	} {
		if got := s.titleNewsLocked(c.conv, c.title); got != c.want {
			t.Fatalf("step %d (%q, %q): %v, want %v", i, c.conv, c.title, got, c.want)
		}
	}
}
