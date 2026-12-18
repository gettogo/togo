package goose

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
)

// The followed session's name is the conversation's title: a real Goose
// database's, and in rows shaped like it, "CLI Session" (the name Goose's
// CLI gives a session before it names it), a name that comes late and one
// that changes. Another folder's session names nothing here.
func TestSessionTitle(t *testing.T) {
	m := newDB(harness.Env{Cwd: "/w/proj"})
	feed(t, m, "sessions.jsonl", map[string]harness.Item{})
	if got := engine.ConversationTitle(m.State()); got != "Conformance approval file" {
		t.Fatalf("recorded title %q", got)
	}

	g := newDB(harness.Env{Cwd: "/w/proj"})
	row := func(id, dir, name, updated string) {
		g.Map(harness.Record{At: time.Unix(1, 0), Data: json.RawMessage(`{"id": "` + id + `", "working_dir": "` + dir +
			`", "goose_mode": "auto", "name": "` + name + `", "created_at": "2026-12-17 10:00:00", "updated_at": "` + updated + `"}`)})
	}
	for _, c := range []struct{ id, dir, name, updated, want string }{
		{"20261217_1", "/w/proj", "CLI Session", "2026-12-17 10:00:00", ""},
		{"20261217_1", "/w/proj", "Fix the parser test", "2026-12-17 10:00:30", "Fix the parser test"},
		{"20261217_9", "/w/other", "Elsewhere", "2026-12-17 10:00:40", "Fix the parser test"},
		{"20261217_1", "/w/proj", "Parser and lexer", "2026-12-17 10:01:00", "Parser and lexer"},
	} {
		row(c.id, c.dir, c.name, c.updated)
		if got := engine.ConversationTitle(g.State()); got != c.want {
			t.Fatalf("after %s %q: title %q, want %q", c.id, c.name, got, c.want)
		}
	}
}

// The chat moves after a lookup that runs off the lock, when a later State
// or Woken chooses again, not when a row passes by. The title is the
// session's the chat then follows, not the one it left: the recorded
// session's, then the new one's.
func TestTitleFollowsAMoveAfterTheLookup(t *testing.T) {
	recorded := `{"id": "20261108_4", "working_dir": "/w/proj", "goose_mode": "chat", "name": "Conformance approval file", "created_at": "2026-11-08 01:29:27", "updated_at": "2026-11-08 01:30:21"}`
	m := newDB(gooseEnv(t, &soloProcs{}))
	m.Map(harness.Record{At: time.Unix(1, 0), Data: json.RawMessage(recorded)})
	m.Map(row(t, userRow(1, "20261108_4")))
	if got := engine.ConversationTitle(m.State()); got != "Conformance approval file" {
		t.Fatalf("recorded title %q", got)
	}
	b := sess("b", "2026-11-08 01:40:00")
	b["name"] = "Parser and lexer"
	m.Map(row(t, b))
	if got := settles(m, "b"); got != "b" {
		t.Fatalf("session %q, want b", got)
	}
	if got := engine.ConversationTitle(m.State()); got != "Parser and lexer" {
		t.Fatalf("after the move the title is %q, want b's", got)
	}
}
