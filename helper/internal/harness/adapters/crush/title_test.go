package crush

import (
	"encoding/json"
	"testing"
	"time"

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

// The chat moves after a lookup that runs off the lock, when a later State
// or Woken chooses again, not when a row passes by. The title is the
// session's the chat then follows, not the one it left: the recorded
// session's, then the new one's.
func TestTitleFollowsAMoveAfterTheLookup(t *testing.T) {
	recorded := `{"id": "e78ad987-bdbc-4d2a-9165-4bf1ae2db096", "title": "Reading file contents with tools", "created_at": 1794108512, "updated_at": 1794108521}`
	m := newDB(crushEnv(t, &soloProcs{}))
	m.Map(harness.Record{At: time.Unix(1, 0), Data: json.RawMessage(recorded)})
	m.Map(rec(t, userMsg(sid)))
	if got := engine.ConversationTitle(m.State()); got != "Reading file contents with tools" {
		t.Fatalf("recorded title %q", got)
	}
	m.Map(rec(t, map[string]any{"id": "b", "title": "Parser and lexer", "created_at": 1794108600, "updated_at": 1794108600}))
	if got := settles(m, "b"); got != "b" {
		t.Fatalf("session %q, want b", got)
	}
	if got := engine.ConversationTitle(m.State()); got != "Parser and lexer" {
		t.Fatalf("after the move the title is %q, want b's", got)
	}
}
