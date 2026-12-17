package omp

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// follow maps records as the engine does: when a record names another
// conversation, the chat starts over on it with a fresh mapper, which the
// old one carries what it holds for it (harness.Carrier), and the record
// is mapped again by the fresh one. It returns the mapper in use.
func follow(t *testing.T, m *session, recs []harness.Record, step func(i int, m *session)) *session {
	t.Helper()
	for i, r := range recs {
		was := m.State()[harness.StateConversation]
		m.Map(r)
		if now := m.State()[harness.StateConversation]; was != "" && now != was {
			fresh := newSession(env())
			if c, ok := any(m).(harness.Carrier); ok {
				c.Carry(fresh)
			}
			m = fresh
			m.Map(r)
		}
		if step != nil {
			step(i, m)
		}
	}
	return m
}

// omp writes a file's title record before its header (testdata/session.jsonl).
// A /resume from A to B reads B's title while the chat is still on A: it is
// B's, so A keeps its own, and B has it once its header is read.
func TestTitleBeforeTheHeaderIsTheNextConversations(t *testing.T) {
	const fileA, fileB = "/s/2026_aaaa1111.jsonl", "/s/2026-11-06T10-00-00-000Z_0b7c1f2a9e.jsonl"
	a := []harness.Record{
		line("session", `{"type":"title","v":1,"title":"Audit the lexer","source":"auto","updatedAt":"2026-11-06T09:00:00.000Z"}`),
		line("session", `{"type":"session","version":3,"id":"aaaa1111","timestamp":"2026-11-06T09:00:00.000Z","cwd":"/Users/dev/project"}`),
	}
	for i := range a {
		a[i].File = fileA
	}
	b := records(t, "session.jsonl", "session")
	for i := range b {
		b[i].File = fileB
	}
	m := follow(t, newSession(env()), a, nil)
	if got := m.State()["title"]; got != "Audit the lexer" {
		t.Fatalf("A's title %q", got)
	}
	m = follow(t, m, b, func(i int, m *session) {
		st := m.State()
		switch {
		case i == 0 && st["title"] != "Audit the lexer":
			t.Fatalf("B's title record, read on A, made A's title %q", st["title"])
		case i == 1 && (st[harness.StateConversation] != "0b7c1f2a9e" || st["title"] != "Fix the parser test"):
			t.Fatalf("after B's header: conversation %q, title %q", st[harness.StateConversation], st["title"])
		}
	})
	if got := m.State()["title"]; got != "Fix the parser test" {
		t.Fatalf("B's title at the end %q", got)
	}
}
