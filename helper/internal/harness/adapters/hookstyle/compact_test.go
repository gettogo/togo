package hookstyle

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// Droid, Copilot CLI and Cursor CLI send a hook before a compaction and none
// after it, so the chat shows its notice from the one they send.
var preCompactCases = []struct {
	agent, event, payload string
	opts                  Options
}{
	{"droid", "PreCompact", `{"session_id":"s1","hook_event_name":"PreCompact","trigger":"manual","message_count":12}`, Options{CompactOnPre: true}},
	{"copilot", "preCompact", `{"sessionId":"s1","cwd":"/w","trigger":"auto"}`, Options{CompactOnPre: true}},
	{"cursor", "preCompact", `{"conversation_id":"s1","trigger":"auto","context_usage_percent":96,"messages_to_compact":12}`, Options{CompactOnPre: true}},
}

func compactedNotices(items []harness.Item) []harness.Item {
	var out []harness.Item
	for _, x := range items {
		if x.Notice != nil && x.Notice.Code == harness.NoticeCompacted {
			out = append(out, x)
		}
	}
	return out
}

func mapHook(t *testing.T, m *Mapper, agent, event, payload string, at time.Time) []harness.Item {
	t.Helper()
	d, _ := For(agent)
	_, norm, err := Normalize(d, event, []byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	items, _ := m.Map(harness.Record{Source: "hooks", At: at, Data: norm})
	return items
}

func TestPreCompactShowsNoticeOnce(t *testing.T) {
	for _, c := range preCompactCases {
		t.Run(c.agent, func(t *testing.T) {
			c.opts.Name = c.agent + ".hooks"
			m := New(harness.Env{SessionID: "s_" + c.agent}, c.opts)
			got := compactedNotices(mapHook(t, m, c.agent, c.event, c.payload, t0))
			if len(got) != 1 || got[0].Notice.Text != "Compaction requested" {
				t.Fatalf("pre-compact notices %+v", got)
			}
			// An agent that also sends PostCompact must not show it twice.
			if more := compactedNotices(mapHook(t, m, c.agent, "PostCompact", `{"session_id":"s1"}`, t0.Add(time.Second))); len(more) != 0 {
				t.Fatalf("post-compact after pre shows again: %+v", more)
			}
			// The next compaction shows its own notice.
			if again := compactedNotices(mapHook(t, m, c.agent, c.event, c.payload, t0.Add(time.Minute))); len(again) != 1 {
				t.Fatalf("second compaction notices %+v", again)
			}
			// Replay after a helper restart gives the same record ids.
			m2 := New(harness.Env{SessionID: "s_" + c.agent}, c.opts)
			re := compactedNotices(mapHook(t, m2, c.agent, c.event, c.payload, t0))
			if len(re) != 1 || re[0].ID != got[0].ID {
				t.Fatalf("replay id %+v vs %+v", re, got)
			}
		})
	}
}

// Without the option a PreCompact shows nothing, and PostCompact still does.
func TestPreCompactAloneIsSilentByDefault(t *testing.T) {
	m := New(harness.Env{SessionID: "s_x"}, Options{Name: "droid.hooks"})
	if got := compactedNotices(mapHook(t, m, "droid", "PreCompact", `{"session_id":"s1"}`, t0)); len(got) != 0 {
		t.Fatalf("notices %+v", got)
	}
	if got := compactedNotices(mapHook(t, m, "droid", "PostCompact", `{"session_id":"s1"}`, t0)); len(got) != 1 || got[0].Notice.Text != "Conversation compacted" {
		t.Fatalf("post-compact notices %+v", got)
	}
}
