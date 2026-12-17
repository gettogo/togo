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
