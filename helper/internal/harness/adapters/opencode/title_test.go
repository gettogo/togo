package opencode

import (
	"encoding/json"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
)

func titleAfter(m harness.Mapper, recs []harness.Record) string {
	for _, r := range recs {
		m.Map(r)
	}
	return engine.ConversationTitle(m.State())
}

func titleEvent(t *testing.T, v any) harness.Record {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return harness.Record{Source: "events", At: t0, Data: b}
}

// The main session's title is the conversation's, in the recorded 1.x,
// 2.x and Kilo streams. OpenCode's default title, "New session - " and
// the time, is none: a real Kilo session keeps it while offline.
func TestRecordedTitles(t *testing.T) {
	env := harness.Env{SessionID: "s", Cwd: "/tmp/work"}
	if got := titleAfter(NewEvents(env), recorded(t)); got != "togo spike" {
		t.Errorf("1.x: %q", got)
	}
	if got := titleAfter(NewEvents(env), recordedSSE(t, "../kilo/testdata/events.sse")); got != "spike" {
		t.Errorf("Kilo: %q", got)
	}
	if got := titleAfter(NewEvents(env), jsonl(t, "testdata/kilo/offline.jsonl")); got != "" {
		t.Errorf("Kilo's default title was taken: %q", got)
	}
	// The 2.x stream names two conversations; the last is followed, and
	// OpenCode renames it after its first prompt.
	if got := titleAfter(NewEvents2(env), recordedSSE(t, "testdata/v2/events.sse")); got != "Reply ok" {
		t.Errorf("2.x: %q", got)
	}
}

// In events shaped like the recorded ones: a default first, a title made
// late, a change, a child session's title that stays the child's, and a
// new main session that starts without the last one's title.
func TestTitleArrivesAndChanges(t *testing.T) {
	info := func(id, parent, title string) harness.Record {
		in := map[string]any{"id": id, "title": title, "directory": "/tmp/work"}
		if parent != "" {
			in["parentID"] = parent
		}
		return titleEvent(t, map[string]any{"type": "session.updated", "properties": map[string]any{"sessionID": id, "info": in}})
	}
	m := NewEvents(harness.Env{SessionID: "s", Cwd: "/tmp/work"})
	for _, c := range []struct {
		rec  harness.Record
		want string
	}{
		{info("ses_main", "", "New session - 2026-12-17T10:00:00.000Z"), ""},
		{info("ses_main", "", "Fix the parser test"), "Fix the parser test"},
		{info("ses_child", "ses_main", "Explore the parser (@explore subagent)"), "Fix the parser test"},
		{info("ses_main", "", "Parser and lexer"), "Parser and lexer"},
	} {
		if got := titleAfter(m, []harness.Record{c.rec}); got != c.want {
			t.Fatalf("title %q, want %q", got, c.want)
		}
	}
	m.mu.Lock()
	m.setMain("ses_other")
	m.mu.Unlock()
	if got := engine.ConversationTitle(m.State()); got != "" {
		t.Fatalf("a new conversation kept the last one's title: %q", got)
	}

	m2 := NewEvents2(harness.Env{SessionID: "s", Cwd: "/tmp/work"})
	ev2 := func(typ string, data map[string]any) harness.Record {
		return titleEvent(t, map[string]any{"id": "evt_" + typ, "type": typ, "data": data})
	}
	for _, c := range []struct {
		rec  harness.Record
		want string
	}{
		{ev2("session.created", map[string]any{"sessionID": "ses_main", "slug": "glowing-otter"}), ""},
		{ev2("session.created", map[string]any{"sessionID": "ses_child", "parentID": "ses_main", "title": "Explore"}), ""},
		{ev2("session.renamed", map[string]any{"sessionID": "ses_child", "title": "Explore the parser"}), ""},
		{ev2("session.renamed", map[string]any{"sessionID": "ses_main", "title": "Reply ok"}), "Reply ok"},
		{ev2("session.renamed", map[string]any{"sessionID": "ses_main", "title": "Reply ok twice"}), "Reply ok twice"},
	} {
		if got := titleAfter(m2, []harness.Record{c.rec}); got != c.want {
			t.Fatalf("2.x: title %q, want %q", got, c.want)
		}
	}
}

// A resumed 2.x conversation's title is in its own session object, read
// with its past (GET /api/session/{id}, 2.2.5-session-busy.json): a chat
// not renamed after the resume still has it.
func TestResumedTitleFromTheSessionObject(t *testing.T) {
	m := NewEvents2(harness.Env{Cwd: "/w"})
	m.Map(pastRec(t, historyMessage, realMain, json.RawMessage(`{"id":"msg_2018b0717001a9E5732DHgCdVv","type":"user","text":"Write","time":{"created":1795322218273}}`)))
	m.Map(pastRec(t, historyInfo, realMain, busyInfo(t)))
	if got := engine.ConversationTitle(m.State()); got != "note.txt one-word report" {
		t.Fatalf("title %q after the session object", got)
	}
	// Another session's object names nothing here.
	other := busyInfo(t)
	other["id"], other["title"] = "ses_other", "Elsewhere"
	m.Map(pastRec(t, historyInfo, "ses_other", other))
	if got := engine.ConversationTitle(m.State()); got != "note.txt one-word report" {
		t.Fatalf("title %q after another session's object", got)
	}
}
