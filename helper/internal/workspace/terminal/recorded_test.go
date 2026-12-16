package terminal

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// agentCase is an agent's recorded material and what its adapter makes of
// it, as the engine would publish it.
type agentCase struct {
	name, agent, cwd string
	batches          func(t testing.TB, session string) []engine.Published
}

// agentCases are the recordings in the repository: Pi's documented
// session, OpenCode 1 and 2 event streams, a real Claude Code transcript,
// Droid's hooks (the hook agent), Codex's app-server and a real
// Crush database (the database agent).
var agentCases = []agentCase{
	{"pi", "pi", "/Users/user/proj", func(t testing.TB, s string) []engine.Published {
		return mapped(t, s, "pi.session", harness.Env{Cwd: "/Users/user/proj"},
			lines(t, adapterData("pisession", "testdata", "session.jsonl"), "session", ""))
	}},
	{"opencode1", "opencode", "/Users/me/proj", func(t testing.TB, s string) []engine.Published {
		return mapped(t, s, "opencode.events", harness.Env{SessionID: s, Cwd: "/Users/me/proj"},
			sse(t, adapterData("opencode", "testdata", "events.sse")))
	}},
	{"opencode2", "opencode", "/tmp/work", func(t testing.TB, s string) []engine.Published {
		return mapped(t, s, "opencode2.events", harness.Env{SessionID: s, Cwd: "/tmp/work"},
			sse(t, adapterData("opencode", "testdata", "v2", "events.sse")))
	}},
	{"claude", "claude", "/HOME/proj", func(t testing.TB, s string) []engine.Published {
		file := "/HOME/.claude/projects/-HOME-proj/ca4d237e-2b33-48c7-914c-8a8a6f490d08.jsonl"
		return mapped(t, s, "claude.transcript", harness.Env{Cwd: "/HOME/proj"},
			lines(t, adapterData("claude", "testdata", "transcript-real.jsonl"), "transcript", file))
	}},
	{"droid", "droid", "/Users/jamie/proj", func(t testing.TB, s string) []engine.Published {
		return mapped(t, s, "droid.hooks", harness.Env{SessionID: s, Cwd: "/Users/jamie/proj"},
			hooks(t, "droid", adapterData("droid", "testdata", "hooks-ask.jsonl")))
	}},
	{"codex", "codex", "/Users/me/proj", func(t testing.TB, s string) []engine.Published {
		return mapped(t, s, "codex.appserver", harness.Env{SessionID: s, Cwd: "/Users/me/proj"},
			codexRecords(t, adapterData("codex", "testdata", "appserver-0167.jsonl")))
	}},
	{"crush", "crush", "/w/proj", func(t testing.TB, s string) []engine.Published {
		return mapped(t, s, "crush.db", harness.Env{Cwd: "/w/proj"},
			lines(t, adapterData("crush", "testdata", "db-questions.jsonl"), "chat", ""))
	}},
}

// expected counts what the store should hold for the batches: one
// message per entry the agent recorded, keyed by its own id, per
// conversation, and one run per turn of the main conversation.
func expected(batches []engine.Published) (msgs map[string]map[string]bool, runs map[string]map[string]bool) {
	msgs, runs = map[string]map[string]bool{}, map[string]map[string]bool{}
	for _, p := range batches {
		if msgs[p.Conversation] == nil {
			msgs[p.Conversation], runs[p.Conversation] = map[string]bool{}, map[string]bool{}
		}
		for _, it := range p.Items {
			if u, ok := runOf(it); ok {
				runs[p.Conversation][u.Native] = true
				continue
			}
			if it.Kind == harness.KindTurn {
				continue
			}
			msgs[p.Conversation][it.ID] = true
		}
	}
	return msgs, runs
}

// Every recorded session becomes conversations named by the agent's own
// ids, holding each entry once, in the order the agent wrote them, with
// every request beside the run it belongs to.
func TestRecordedSessionsBecomeConversations(t *testing.T) {
	for _, tc := range agentCases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, t.TempDir(), Options{Page: 7})
			defer r.close()
			const sid = "s1"
			r.session(sid, tc.agent, tc.cwd, 4242)
			batches := tc.batches(t, sid)
			if len(batches) == 0 {
				t.Fatal("the recording maps to nothing")
			}
			publish(r.term, batches)
			r.flush()
			st := read(t, r.st)
			msgs, _ := expected(batches)
			for native, keys := range msgs {
				if native == "" {
					continue
				}
				c := st.conversationOf(t, sid, native)
				if c.Route != "terminal" || c.SessionID != sid || c.Agent != tc.agent {
					t.Fatalf("conversation %+v", c)
				}
				got := map[string]bool{}
				var last int64
				for _, m := range st.messages[c.ID] {
					n, err := m.Position.Number()
					if err != nil || n <= last {
						t.Fatalf("positions out of order at %s", m.ID)
					}
					last = n
					if m.Item != nil {
						if got[m.Item.ID] {
							t.Fatalf("entry %s twice", m.Item.ID)
						}
						got[m.Item.ID] = true
					}
				}
				for k := range keys {
					if !got[k] && !skipped(batches, k) {
						t.Fatalf("entry %s missing from %s (%d of %d)", k, native, len(got), len(keys))
					}
				}
			}
			for _, q := range st.requests {
				if q.RunID == "" {
					t.Fatalf("request %s without a run", q.ID)
				}
			}
		})
	}
}

// skipped reports an entry that is rightly not a message: an approval its
// question item stands for, or one with nothing to choose that was closed.
func skipped(batches []engine.Published, id string) bool {
	for _, p := range batches {
		for _, it := range p.Items {
			if it.ID == id && it.Kind == harness.KindApproval && it.Approval != nil &&
				(it.Approval.Owner != "" || it.Approval.Resolved != "") {
				return true
			}
		}
	}
	return false
}

// The same records read again, as after a helper restart or a file read
// from its start, change no id, position or time.
func TestReplayChangesNothing(t *testing.T) {
	for _, tc := range agentCases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, t.TempDir(), Options{Page: 5})
			defer r.close()
			r.session("s1", tc.agent, tc.cwd, 7)
			batches := tc.batches(t, "s1")
			publish(r.term, batches)
			r.flush()
			before := read(t, r.st)
			for i := range batches {
				batches[i].Restoring = true
			}
			publish(r.term, batches)
			r.flush()
			after := read(t, r.st)
			sameMessages(t, before, after)
		})
	}
}

func sameMessages(t testing.TB, before, after state) {
	t.Helper()
	if len(before.convs) != len(after.convs) {
		t.Fatalf("%d conversations, then %d", len(before.convs), len(after.convs))
	}
	for id, ms := range before.messages {
		got := after.messages[id]
		if len(got) != len(ms) {
			t.Fatalf("%s: %d messages, then %d", id, len(ms), len(got))
		}
		for i, m := range ms {
			if g := got[i]; g.ID != m.ID || g.Position != m.Position || !g.At.Equal(m.At) {
				t.Fatalf("%s: message %d was %s/%s/%s, now %s/%s/%s", id, i, m.ID, m.Position, m.At, g.ID, g.Position, g.At)
			}
		}
	}
}

func messagesOf(st state, kind string) []*workspace.Message {
	var out []*workspace.Message
	for _, ms := range st.messages {
		for _, m := range ms {
			if m.Item != nil && m.Item.Kind == kind {
				out = append(out, m)
			}
		}
	}
	return out
}
