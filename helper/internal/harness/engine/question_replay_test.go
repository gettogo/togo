package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/hookstyle"
	"github.com/gettogo/togo/helper/internal/harness/source"

	_ "github.com/gettogo/togo/helper/internal/harness/adapters/claude"
	_ "github.com/gettogo/togo/helper/internal/harness/adapters/cline"
	_ "github.com/gettogo/togo/helper/internal/harness/adapters/copilot"
	_ "github.com/gettogo/togo/helper/internal/harness/adapters/crush"
	_ "github.com/gettogo/togo/helper/internal/harness/adapters/droid"
	_ "github.com/gettogo/togo/helper/internal/harness/adapters/kimi"
	_ "github.com/gettogo/togo/helper/internal/harness/adapters/omp"
	_ "github.com/gettogo/togo/helper/internal/harness/adapters/vibe"
)

// Stop a real recording at its first open question. Only the agent's
// records (the on-disk hook log for Copilot and Droid) cross the restart.
func TestQuestionIdentityOnReplay(t *testing.T) {
	for _, tc := range []struct{ mapper, feed, file string }{
		{"claude.transcript", "transcript", "transcript-cases.jsonl"},
		{"omp.session", "session", "ask.jsonl"},
		{"omp.session", "session", "ask-form-19.jsonl"},
		{"cline.messages", "messages", "ask.messages.json"},
		{"crush.db", "session", "db-questions.jsonl"},
		{"kimi.wire", "wire", "wire-question.jsonl"},
		{"vibe.session", "session", "journal-ask.jsonl"},
		{"copilot.hooks", "events", "hooks-ask.jsonl"},
		{"droid.hooks", "events", "session-ask-spec.jsonl"},
	} {
		agent, _, _ := strings.Cut(tc.mapper, ".")
		check := func(t *testing.T, missing bool) {
			home := t.TempDir()
			id := "s_ask_" + agent
			t.Cleanup(func() { hookstyle.UnmarkLive(id) })
			lines := questionRecords(t, agent, tc.file, home)
			if missing {
				for i, line := range lines {
					lines[i] = withoutAskTimes(t, line)
				}
			}
			start := func() (*Engine, *sess) {
				e, _ := newFake(t, id, "1.2.3", func(c *Config) {
					c.Home = home
					if tc.feed == "events" {
						c.TogoHome = home
					}
					if agent == "cline" {
						sessions := c.Sessions.(fakeSessions)
						info := sessions[id]
						info.Cwd = "/Users/jamie/proj"
						info.CreatedAt = time.Date(2026, 11, 10, 18, 14, 40, 0, time.UTC)
						sessions[id] = info
					}
				})
				useReplayMapper(e, tc.mapper)
				e.adapters["fake"].Actions = e.adapters[agent].Actions
				s, err := e.served(t.Context(), id)
				if err != nil {
					t.Fatal(err)
				}
				return e, s
			}
			open := func(e *Engine) (harness.Item, bool) {
				items, _, _ := e.log.Since(id, 0, 0)
				for _, it := range items {
					if q := it.Question; q != nil && len(q.Answered) == 0 && (q.Answerable == nil || *q.Answerable) {
						return it, true
					}
				}
				return harness.Item{}, false
			}
			e, s := start()
			now := time.Now().UTC()
			var before harness.Item
			for i, line := range lines {
				s.record(t.Context(), tc.mapper, harness.Record{Source: tc.feed, At: now.Add(time.Duration(i) * time.Millisecond), Data: line})
				if it, ok := open(e); ok {
					before = harness.Clone(it)
					lines = lines[:i+1]
					break
				}
			}
			if before.ID == "" {
				t.Fatal("no answerable question in the live recording")
			}
			e.Unload(id)
			fresh, next := start()
			if tc.feed != "events" {
				next.record(t.Context(), tc.mapper, harness.Record{Source: tc.feed, At: now.Add(time.Hour), Replay: lines})
			}
			after, ok := open(fresh)
			if !ok {
				t.Fatal("recorded question did not reopen")
			}
			t.Logf("live %s %s, restored %s %s", before.ID, before.At, after.ID, after.At)
			if before.ID != after.ID || questionIdentity(before) != questionIdentity(after) {
				t.Fatal("the mark would not match after a restart")
			}
			if tc.feed == "events" {
				fresh.Unload(id)
				h := hookStore{path: hookStorePath(home, id, 1)}
				saved := h.load(time.Now())
				if len(saved) < 2 {
					t.Fatal("missing hook prefix")
				}
				h.compact(saved[len(saved)-1:])
				cut, _ := start()
				last, ok := open(cut)
				if !ok || questionIdentity(last) != questionIdentity(before) {
					t.Fatalf("hook log cut mid-turn: %q reopened as %q", before.ID, last.ID)
				}
			}
			if missing {
				if before.At.Equal(after.At) || !before.Question.UnrecordedTime || !after.Question.UnrecordedTime {
					t.Fatal("did not exercise the changing display clock")
				}
			} else if before.At.IsZero() || !before.At.Equal(after.At) || before.Question.UnrecordedTime {
				t.Fatal("lost the recorded question time")
			}
		}
		t.Run(tc.mapper+"/"+tc.file, func(t *testing.T) { check(t, false) })
		switch agent {
		case "claude", "omp", "kimi", "vibe":
			t.Run(tc.mapper+"/"+tc.file+"/no-time", func(t *testing.T) { check(t, true) })
		}
	}
}

func questionRecords(t *testing.T, agent, file, home string) []json.RawMessage {
	t.Helper()
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join("../adapters", agent, "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	b := read(file)
	if agent == "cline" {
		// The messages feed is a single document. The second message
		// contains the call, the following messages contain its answer.
		var doc struct {
			SessionID string
			Messages  []json.RawMessage
		}
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(home, ".cline", "data", "sessions", doc.SessionID)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, doc.SessionID+".json"), read("ask.json"), 0600); err != nil {
			t.Fatal(err)
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(b, &raw); err != nil {
			t.Fatal(err)
		}
		raw["messages"], _ = json.Marshal(doc.Messages[:2])
		data, err := json.Marshal(raw)
		if err != nil {
			t.Fatal(err)
		}
		return []json.RawMessage{data}
	}
	lines := source.Records(b, 1<<30)
	if agent == "droid" {
		return droidQuestionHooks(t, read("hooks-real-exec.jsonl"), lines[0])
	}
	if agent == "copilot" {
		dialect, ok := hookstyle.For(agent)
		if !ok {
			t.Fatal("missing hook dialect")
		}
		for i, line := range lines {
			var c struct {
				Event   string
				Payload json.RawMessage
			}
			if err := json.Unmarshal(line, &c); err != nil {
				t.Fatal(err)
			}
			_, norm, err := hookstyle.Normalize(dialect, c.Event, c.Payload)
			if err != nil {
				t.Fatal(err)
			}
			lines[i] = norm
		}
	}
	return lines
}

// The recorded Droid AskUser is in a transcript. Put its name and input
// in a captured PreToolUse envelope. Droid sends no call id in that hook.
// Keep the original Execute first so the ask starts partway into a turn.
func droidQuestionHooks(t *testing.T, capture, ask []byte) []json.RawMessage {
	t.Helper()
	var entry struct {
		Message struct{ Content []map[string]json.RawMessage }
	}
	if err := json.Unmarshal(ask, &entry); err != nil {
		t.Fatal(err)
	}
	call := entry.Message.Content[0]
	dialect, _ := hookstyle.For("droid")
	for _, line := range source.Records(capture, 1<<30) {
		var h struct {
			Event   string
			Payload map[string]json.RawMessage
		}
		if err := json.Unmarshal(line, &h); err != nil {
			t.Fatal(err)
		}
		if h.Event != "PreToolUse" {
			continue
		}
		normalize := func() json.RawMessage {
			b, err := json.Marshal(h.Payload)
			if err != nil {
				t.Fatal(err)
			}
			_, data, err := hookstyle.Normalize(dialect, h.Event, b)
			if err != nil {
				t.Fatal(err)
			}
			return data
		}
		first := normalize()
		h.Payload["tool_name"], h.Payload["tool_input"] = call["name"], call["input"]
		return []json.RawMessage{first, normalize()}
	}
	t.Fatal("no recorded PreToolUse")
	return nil
}

// Remove both the outer and nested timestamps without changing call ids.
func withoutAskTimes(t *testing.T, line json.RawMessage) json.RawMessage {
	var strip func(any)
	strip = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			delete(x, "timestamp")
			delete(x, "time")
			delete(x, "createdAt")
			for _, child := range x {
				strip(child)
			}
		case []any:
			for _, child := range x {
				strip(child)
			}
		}
	}
	var v any
	if err := json.Unmarshal(line, &v); err != nil {
		t.Fatal(err)
	}
	strip(v)
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
