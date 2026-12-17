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
		if got := s.titleNewsLocked(c.conv, c.title, false); got != c.want {
			t.Fatalf("step %d (%q, %q): %v, want %v", i, c.conv, c.title, got, c.want)
		}
	}
}

// A title is gone only when the agent says it took it back, and only for
// the conversation it names. A state with no title knows none: a fresh
// mapper that has not read the title again removes nothing, and a removal
// counts also for a conversation this session told no title (A, B, A).
func TestTitleGone(t *testing.T) {
	for i, c := range []struct {
		state map[string]string
		conv  string
		want  bool
	}{
		{map[string]string{"conversation": "c1"}, "c1", false},
		{map[string]string{"conversation": "c1", "title_gone": "c1"}, "c1", true},
		{map[string]string{"conversation": "c1", "title_gone": "c2"}, "c1", false},
		{map[string]string{"conversation": "c1", "title_gone": "c1", "title": "Parser"}, "c1", false},
		{map[string]string{"title_gone": "c1"}, "", false},
	} {
		if got := titleGone(c.state, c.conv); got != c.want {
			t.Fatalf("case %d %v: %v, want %v", i, c.state, got, c.want)
		}
	}
}

// What the observer was told decides what is news: a removal is told once
// per conversation, and again after a title came back.
func TestTitleKey(t *testing.T) {
	s := &sess{titleSaid: titleKey("B", "Lexer", false)}
	if !s.titleNewsLocked("A", "", true) {
		t.Fatal("A's removal after B was not news")
	}
	if s.titleNewsLocked("A", "", true) {
		t.Fatal("A's removal was news twice")
	}
	if !s.titleNewsLocked("A", "Parser", false) || !s.titleNewsLocked("A", "", true) {
		t.Fatal("a title and its removal again were not news")
	}
	if s.titleNewsLocked("A", "", false) {
		t.Fatal("no title known was news")
	}
}
