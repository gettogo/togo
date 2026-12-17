package crush

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
)

// The followed session's title is the conversation's: a real Crush
// database's, and in rows shaped like it, the default before Crush makes
// one, a title that comes late and one that changes.
func TestSessionTitle(t *testing.T) {
	m := newDB(harness.Env{Cwd: "/w/proj"})
	feedFile(t, m, "db-sessions.jsonl", map[string]harness.Item{})
	if got := engine.ConversationTitle(m.State()); got != "Reading file contents with tools" {
		t.Fatalf("recorded title %q", got)
	}
	q := newDB(harness.Env{Cwd: "/w/proj"})
	feedFile(t, q, "db-questions.jsonl", map[string]harness.Item{})
	if got := engine.ConversationTitle(q.State()); got != "" {
		t.Fatalf("the default title was taken: %q", got)
	}

	g := newDB(harness.Env{Cwd: "/w/proj"})
	final := map[string]harness.Item{}
	for _, c := range []struct{ row, want string }{
		{`{"id": "s1", "title": "New Session", "created_at": 1794334309, "updated_at": 1794334309}`, ""},
		{`{"id": "s1", "title": "Untitled Session", "created_at": 1794334309, "updated_at": 1794334310}`, ""},
		{`{"id": "s1", "title": "Fix the parser test", "created_at": 1794334309, "updated_at": 1794334320}`, "Fix the parser test"},
		{`{"id": "s1", "title": "Parser and lexer", "created_at": 1794334309, "updated_at": 1794334330}`, "Parser and lexer"},
	} {
		feedRow(g, c.row, final)
		if got := engine.ConversationTitle(g.State()); got != c.want {
			t.Fatalf("after %s: title %q, want %q", c.row, got, c.want)
		}
	}
}
