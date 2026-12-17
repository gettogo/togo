package codex

import (
	"encoding/json"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
)

// The main thread's name is the conversation's title: in the recorded
// 0.167 app server it comes with the resumed thread; the other recordings'
// threads have none (null), and their preview, the first prompt in full,
// is no title.
func TestRecordedThreadName(t *testing.T) {
	m := NewAppServer(harness.Env{SessionID: "s_0167", Cwd: "/Users/me/proj"})
	run(m, records(t, "appserver-0167.jsonl"))
	if got := engine.ConversationTitle(m.State()); got != "Check example.com response" {
		t.Fatalf("0167: %q", got)
	}
	n := NewAppServer(harness.Env{SessionID: "s_turn"})
	run(n, records(t, "appserver-turn.jsonl"))
	if got := engine.ConversationTitle(n.State()); got != "" {
		t.Fatalf("a thread without a name has the title %q", got)
	}
}

// thread/name/updated ({threadId, threadName}, as the app server's schema
// names it): a name that comes late, one that changes, a subagent's that
// stays its own, and a new main thread without the last one's name.
func TestThreadNameUpdated(t *testing.T) {
	m := NewAppServer(harness.Env{SessionID: "s_name"})
	m.Map(resumeOf(t, threadA, 1794000100))
	m.Map(subagentOf(t, "019a0000-0000-7000-8000-0000000000c3", threadA))
	named := func(thread, name string) {
		b, _ := json.Marshal(map[string]any{"method": "thread/name/updated", "params": map[string]any{"threadId": thread, "threadName": name}})
		m.Map(harness.Record{At: t0, Data: b})
	}
	for _, c := range []struct{ thread, name, want string }{
		{threadA, "Fix the parser test", "Fix the parser test"},
		{"019a0000-0000-7000-8000-0000000000c3", "Explore the parser", "Fix the parser test"},
		{threadA, "Parser and lexer", "Parser and lexer"},
	} {
		named(c.thread, c.name)
		if got := engine.ConversationTitle(m.State()); got != c.want {
			t.Fatalf("after %s %q: title %q, want %q", c.thread, c.name, got, c.want)
		}
	}
	m.mu.Lock()
	m.setMain(threadB)
	m.mu.Unlock()
	if got := engine.ConversationTitle(m.State()); got != "" {
		t.Fatalf("a new main thread kept the last one's name: %q", got)
	}
}

// Codex can take a thread's name back (thread/name/updated with a null
// name). That is said of the thread it names, also when this mapper never
// read the name itself (the chat went A, B, A and A's name was read by an
// earlier mapper); a subagent's says nothing of the conversation, and the
// next thread starts knowing nothing.
func TestThreadNameRemoved(t *testing.T) {
	removed := func(thread string) harness.Record {
		b, _ := json.Marshal(map[string]any{"method": "thread/name/updated", "params": map[string]any{"threadId": thread, "threadName": nil}})
		return harness.Record{At: t0, Data: b}
	}
	m := NewAppServer(harness.Env{SessionID: "s_name"})
	m.Map(resumeOf(t, threadA, 1794000100))
	if got := m.State()[harness.StateTitleGone]; got != "" {
		t.Fatalf("a thread without a name was taken back: %q", got)
	}
	m.Map(subagentOf(t, "019a0000-0000-7000-8000-0000000000c3", threadA))
	m.Map(removed("019a0000-0000-7000-8000-0000000000c3"))
	if got := m.State()[harness.StateTitleGone]; got != "" {
		t.Fatalf("a subagent's removal took the conversation's: %q", got)
	}
	m.Map(removed(threadA))
	if st := m.State(); st[harness.StateTitleGone] != threadA || engine.ConversationTitle(st) != "" {
		t.Fatalf("after the removal: gone %q, title %q", st[harness.StateTitleGone], engine.ConversationTitle(st))
	}
	m, _ = startOver(t, m, resumeOf(t, threadB, 1794000200))
	if got := m.State()[harness.StateTitleGone]; got != "" {
		t.Fatalf("thread B starts with A's removal: %q", got)
	}
}
