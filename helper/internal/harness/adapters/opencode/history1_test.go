package opencode

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// The messages route of OpenCode 1.x and Kilo Code, GET /session/{id}/message,
// recorded from real servers, one session each with a prompt, a read call and
// an answer (no reasoning part came back): OpenCode 1.18.35 and Kilo Code
// 7.8.27. testdata/v1/opencode-1.18.35-messages-limit2.json is the same
// OpenCode session asked with ?limit=2, which answers the newest two messages,
// oldest first. Folders are replaced by /home/user/proj.
var pastFixtures = []struct{ name, file, conv string }{
	{"opencode", "testdata/v1/opencode-1.18.35-messages.json", "ses_dfeeb7e3cffe0ywLIxSOacJZcr"},
	{"kilo", "testdata/v1/kilo-7.8.27-messages.json", "ses_dfeec12aaffesIa581yNwdbLlP"},
}

func messagesRecords(t *testing.T, file, conv string) []harness.Record {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	var out []harness.Record
	for _, m := range list {
		b, _ := json.Marshal(map[string]any{"type": historyMessage, "conversation": conv, "data": m})
		out = append(out, harness.Record{Source: "events", At: time.Now(), Data: b})
	}
	return out
}

func mapAll(m *Events, recs []harness.Record) (items []harness.Item) {
	for _, r := range recs {
		it, _ := m.Map(r)
		items = append(items, it...)
	}
	return items
}

func summarize(items []harness.Item) []string {
	var got []string
	for _, it := range items {
		switch {
		case it.User != nil:
			got = append(got, "user:"+it.User.Text)
		case it.Assistant != nil:
			got = append(got, "assistant:"+it.Assistant.Text)
		case it.Tool != nil:
			got = append(got, "tool:"+it.Tool.Name+":"+it.Tool.State+":"+it.Tool.Subject.Text)
		case it.Turn != nil:
			got = append(got, "turn:"+it.Turn.State)
		}
	}
	return got
}

// After a helper restart the chat shows the conversation as the agent has
// it: the prompt, the tool call and the answer, under the ids the stream
// gave them, with the turn finished. Nothing makes the session look busy.
func TestPastMessagesOfTheMessagesRoute(t *testing.T) {
	for _, f := range pastFixtures {
		t.Run(f.name, func(t *testing.T) {
			m := NewEvents(harness.Env{Cwd: "/home/user/proj"})
			items := mapAll(m, messagesRecords(t, f.file, f.conv))
			got := strings.Join(summarize(items), "\n")
			for _, want := range []string{
				"user:Read the file note.txt with your read tool, then reply with its one word.",
				"tool:read:" + harness.StateOK + ":note.txt",
				"turn:" + harness.StateOK,
			} {
				if !strings.Contains(got, want) {
					t.Errorf("no %q in\n%s", want, got)
				}
			}
			var texts int
			for _, it := range items {
				if it.TurnID == "" {
					t.Errorf("item %s has no turn", it.ID)
				}
				if it.Assistant != nil {
					texts++
					if it.Assistant.Partial {
						t.Errorf("a past answer is partial: %+v", it)
					}
				}
			}
			if texts == 0 {
				t.Error("no assistant text")
			}
			st := m.State()
			if st["harness_session"] != f.conv || st["conversation"] != f.conv || st["working"] != "false" || st["turn"] != "" {
				t.Errorf("state after the past: %v", st)
			}
			if st["provider"] != "openrouter" || st["model_id"] != "anthropic/claude-haiku-4.5" {
				t.Errorf("the model is not the conversation's: %v", st)
			}
			// The stream goes on from here: a prompt and its turn are
			// new, and the idle that ends it closes that turn only.
			live := func(typ, props string) []harness.Item {
				b, _ := json.Marshal(map[string]any{"type": typ, "properties": json.RawMessage(props)})
				it, _ := m.Map(harness.Record{Source: "events", At: time.Now(), Data: b})
				return it
			}
			live("message.updated", `{"sessionID":"`+f.conv+`","info":{"id":"msg_new","role":"user","sessionID":"`+f.conv+`","time":{"created":1795314500000}}}`)
			end := live("session.idle", `{"sessionID":"`+f.conv+`"}`)
			if len(end) != 1 || end[0].ID != "msg_new" || end[0].Turn == nil || end[0].Turn.State != harness.StateOK {
				t.Errorf("the idle ended %+v, want the new turn only", end)
			}
		})
	}
}

// Reading the past again (the engine reads it once per conversation, but a
// message the stream also carries must not appear twice): the same ids, and
// the same items, whether the past comes first or the stream does.
func TestPastMessagesAreIdempotent(t *testing.T) {
	f := pastFixtures[0]
	recs := messagesRecords(t, f.file, f.conv)
	m := NewEvents(harness.Env{Cwd: "/home/user/proj"})
	first, second := summarize(mapAll(m, recs)), summarize(mapAll(m, recs))
	if strings.Join(first, "\n") != strings.Join(second, "\n") {
		t.Errorf("a second read gave other items:\n%v\n%v", first, second)
	}
	// The stream's own copy of the answer has the part's id: one item.
	var ids = map[string]int{}
	for _, it := range mapAll(NewEvents(harness.Env{Cwd: "/home/user/proj"}), recs) {
		ids[it.ID]++
	}
	for id, n := range ids {
		if n > 1 && !strings.HasPrefix(id, "msg_") {
			t.Errorf("item %s is given %d times by one read", id, n)
		}
	}
	live, _ := json.Marshal(map[string]any{"type": "message.part.updated", "properties": map[string]any{
		"sessionID": f.conv, "part": map[string]any{"id": "prt_201149020001PtIYEoeWknNb1z", "sessionID": f.conv, "messageID": "msg_20114846b001tMmGVv0yOAccTo", "type": "text", "text": "I'll read the note.txt file for you.", "time": map[string]any{"start": 1, "end": 2}}}})
	items, _ := m.Map(harness.Record{Source: "events", At: time.Now(), Data: live})
	if len(items) != 1 || items[0].TurnID != "msg_201148262001OYWXI7wXTvTHHI" {
		t.Errorf("a live update of a past part is %+v, want one item in the past turn", items)
	}
}

// A conversation longer than the page starts at an answer: the prompt of its
// first message is not in the past that was read. Its turn is made from the
// answer, so nothing is without a turn.
func TestPastMessagesWithoutTheirPrompt(t *testing.T) {
	m := NewEvents(harness.Env{Cwd: "/home/user/proj"})
	items := mapAll(m, messagesRecords(t, "testdata/v1/opencode-1.18.35-messages-limit2.json", pastFixtures[0].conv))
	var turns int
	for _, it := range items {
		if it.TurnID != "msg_201148262001OYWXI7wXTvTHHI" {
			t.Errorf("item %s is in turn %q", it.ID, it.TurnID)
		}
		if it.Turn != nil {
			turns++
		}
	}
	if turns == 0 {
		t.Error("no turn item for the answers")
	}
}

// A message of another conversation is not this chat's (rule: an adapter
// follows one conversation), and a move to another conversation forgets the
// turns of the first.
func TestPastMessagesOfAnotherConversationAreDropped(t *testing.T) {
	f := pastFixtures[0]
	m := NewEvents(harness.Env{Cwd: "/home/user/proj"})
	if items := mapAll(m, messagesRecords(t, f.file, f.conv)); len(items) == 0 {
		t.Fatal("the past drew nothing")
	}
	if items := mapAll(m, messagesRecords(t, f.file, "ses_other")); len(items) != 0 {
		t.Errorf("another conversation's past drew %d items", len(items))
	}
	m.mu.Lock()
	m.setMain("ses_other")
	n := len(m.past)
	m.mu.Unlock()
	if n != 0 {
		t.Errorf("%d turns of the past are kept after the move", n)
	}
}

// A prompt typed while the past is being read is in the past and also comes
// live (the engine holds the live records and maps them after the past), with
// no answer yet: its message.updated still starts the turn, so the session
// shows as working.
func TestAPromptInThePastAndLiveStartsItsTurn(t *testing.T) {
	const conv = "ses_typed"
	m := NewEvents(harness.Env{Cwd: "/w"})
	m.Map(pastLine(t, conv, map[string]any{"info": map[string]any{"id": "msg_u", "sessionID": conv, "role": "user", "time": map[string]any{"created": 1795314451043}},
		"parts": []any{map[string]any{"id": "prt_u", "sessionID": conv, "messageID": "msg_u", "type": "text", "text": "go"}}}))
	items := liveLine(m, "message.updated", map[string]any{"sessionID": conv, "info": map[string]any{"id": "msg_u", "role": "user", "sessionID": conv, "time": map[string]any{"created": 1795314451043}}})
	if len(items) != 1 || items[0].Turn == nil || items[0].Turn.State != harness.StateRunning || m.State()["working"] != "true" {
		t.Errorf("the live prompt gave %+v, working=%s", items, m.State()["working"])
	}
}

func pastLine(t *testing.T, conv string, msg map[string]any) harness.Record {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"type": historyMessage, "conversation": conv, "data": msg})
	return harness.Record{Source: "events", At: time.Now(), Data: b}
}

func liveLine(m *Events, typ string, props map[string]any) []harness.Item {
	b, _ := json.Marshal(map[string]any{"type": typ, "properties": props})
	it, _ := m.Map(harness.Record{Source: "events", At: time.Now(), Data: b})
	return it
}

// A turn still running when the past is read (a helper restart mid-turn, or
// the terminal picking a conversation whose turn runs): its last answer has
// no completed time. The turn is open and the session working; the answer's
// text is partial and the live stream goes on with it; the tool the past
// shows running ends with its live update; session.idle ends the turn.
func TestAPastTurnStillRunningIsFollowedToItsEnd(t *testing.T) {
	const conv = "ses_run"
	m := NewEvents(harness.Env{Cwd: "/w"})
	user := map[string]any{"info": map[string]any{"id": "msg_u", "sessionID": conv, "role": "user", "time": map[string]any{"created": 1795314451043}},
		"parts": []any{map[string]any{"id": "prt_u", "sessionID": conv, "messageID": "msg_u", "type": "text", "text": "go"}}}
	asst := map[string]any{"info": map[string]any{"id": "msg_a", "sessionID": conv, "role": "assistant", "parentID": "msg_u", "providerID": "p", "modelID": "m",
		"time": map[string]any{"created": 1795314451563}},
		"parts": []any{
			map[string]any{"id": "prt_t", "sessionID": conv, "messageID": "msg_a", "type": "text", "text": "I'll", "time": map[string]any{"start": 1795314452000}},
			map[string]any{"id": "prt_c", "sessionID": conv, "messageID": "msg_a", "type": "tool", "callID": "call_1", "tool": "bash",
				"state": map[string]any{"status": "running", "input": map[string]any{"command": "ls"}, "time": map[string]any{"start": 1795314453000}}}}}
	var items []harness.Item
	for _, msg := range []map[string]any{user, asst} {
		it, _ := m.Map(pastLine(t, conv, msg))
		items = append(items, it...)
	}
	if st := m.State(); st["working"] != "true" || st["turn"] != "msg_u" {
		t.Fatalf("a turn running in the past: state %v", st)
	}
	var turnItem, text *harness.Item
	for i := range items {
		switch {
		case items[i].Turn != nil && items[i].ID == "msg_u":
			turnItem = &items[i]
		case items[i].Assistant != nil:
			text = &items[i]
		}
	}
	if turnItem == nil || turnItem.Turn.State != harness.StateRunning || turnItem.Turn.Ended != nil {
		t.Fatalf("the turn item is %+v, want running", turnItem)
	}
	if text == nil || !text.Assistant.Partial {
		t.Fatalf("the unfinished text is %+v, want partial", text)
	}
	// Live: the text grows, the tool completes, the turn goes idle.
	if it := liveLine(m, "message.part.delta", map[string]any{"sessionID": conv, "partID": "prt_t", "field": "text", "delta": " list"}); len(it) != 1 || it[0].Assistant.Text != "I'll list" {
		t.Errorf("a live delta of the past text gave %+v", it)
	}
	done := liveLine(m, "message.part.updated", map[string]any{"sessionID": conv, "part": map[string]any{"id": "prt_c", "sessionID": conv, "messageID": "msg_a", "type": "tool", "callID": "call_1", "tool": "bash",
		"state": map[string]any{"status": "completed", "input": map[string]any{"command": "ls"}, "output": "a", "time": map[string]any{"start": 1795314453000, "end": 1795314454000}}}})
	if len(done) != 1 || done[0].ID != "call_1" || done[0].Tool.State != harness.StateOK || done[0].TurnID != "msg_u" {
		t.Errorf("the tool's live update gave %+v", done)
	}
	end := liveLine(m, "session.idle", map[string]any{"sessionID": conv})
	var ended bool
	for _, it := range end {
		if it.ID == "msg_u" && it.Turn != nil && it.Turn.State == harness.StateOK && it.Turn.Ended != nil {
			ended = true
		}
	}
	if !ended || m.State()["working"] != "false" {
		t.Errorf("session.idle gave %+v, working=%s", end, m.State()["working"])
	}
}

// A prompt whose answer finished in the past is closed: a later update of it
// without a summary (the first update's shape) opens no turn, so none is left
// open for good.
func TestAFinishedPastPromptOpensNoTurnWhenUpdatedLive(t *testing.T) {
	f := pastFixtures[0]
	m := NewEvents(harness.Env{Cwd: "/home/user/proj"})
	mapAll(m, messagesRecords(t, f.file, f.conv))
	items := liveLine(m, "message.updated", map[string]any{"sessionID": f.conv, "info": map[string]any{"id": "msg_201148262001OYWXI7wXTvTHHI", "role": "user", "sessionID": f.conv, "time": map[string]any{"created": 1795314451043}}})
	if len(items) != 0 || m.State()["working"] != "false" {
		t.Errorf("an update of a finished prompt gave %+v, working=%s", items, m.State()["working"])
	}
}
