package opencode

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// Turns and subagents of a 2.x conversation read from its past (#160). The
// messages route has no turn of its own: a user message opens one, named
// after it as the stream's inbox names it, and the idle marker the server
// writes when an execution ends closes it (testdata/v2/messages.json). A
// child session is listed by the session route (testdata/v2/children.json).

// pastRec is one record of the history read: a message or a child session.
func pastRec(t *testing.T, typ, conv string, data any) harness.Record {
	t.Helper()
	b, err := json.Marshal(map[string]any{"type": typ, "conversation": conv, "data": data})
	if err != nil {
		t.Fatal(err)
	}
	return harness.Record{Source: "events", At: time.Now(), Data: b}
}

// latest is the last item mapped under each id.
type latest map[string]harness.Item

func (l latest) add(items []harness.Item) {
	for _, it := range items {
		l[it.ID] = it
	}
}

func recordedPast(t *testing.T) []json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile("testdata/v2/messages.json")
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	// The route answers newest first; the adapter's `items` reverses it.
	for i, j := 0, len(page.Data)-1; i < j; i, j = i+1, j-1 {
		page.Data[i], page.Data[j] = page.Data[j], page.Data[i]
	}
	return page.Data
}

func TestPastMessagesMakeTheirTurnsAndEndThemAtTheIdleMarker(t *testing.T) {
	m := NewEvents2(harness.Env{Cwd: "/w"})
	got := latest{}
	for pass := 0; pass < 2; pass++ { // read twice: nothing is added
		for _, msg := range recordedPast(t) {
			items, _ := m.Map(pastRec(t, historyMessage, "ses_x", msg))
			got.add(items)
		}
	}
	turns := map[string]harness.Item{}
	for _, it := range got {
		if it.Turn != nil {
			turns[it.ID] = it
		}
	}
	// The ids the stream gives them: "turn-" and the prompt's id.
	for _, id := range []string{"turn-msg_1dba66272001v2ZJ52ZGtILjws", "turn-msg_1dba67cf9001NvZVHGbuhma7ft"} {
		tu, ok := turns[id]
		if !ok || tu.Turn.State != harness.StateOK || tu.Turn.Ended == nil {
			t.Errorf("turn %s is %+v, want one that ended ok", id, tu.Turn)
		}
	}
	if len(turns) != 2 {
		t.Errorf("%d turns, want 2", len(turns))
	}
	if tu := turns["turn-msg_1dba67cf9001NvZVHGbuhma7ft"]; tu.Turn == nil || tu.Turn.Steps != 1 {
		t.Errorf("the second turn counts %+v steps, want its one tool call", tu.Turn)
	}
	for _, it := range got {
		if it.Turn == nil && it.TurnID == "" {
			t.Errorf("%s %s is in no turn", it.Kind, it.ID)
		}
	}
	if st := m.State(); st["working"] != "false" {
		t.Errorf("state after finished turns: %v", st)
	}
}

// A turn with no idle marker after it is running: its later stream events
// belong to it, and its end closes it. A restart in the middle of a turn is
// that.
func TestAPastTurnWithNoIdleMarkerIsFollowedToItsEnd(t *testing.T) {
	m := NewEvents2(harness.Env{Cwd: "/w"})
	got := latest{}
	user := json.RawMessage(`{"id":"msg_u","type":"user","text":"Held","time":{"created":1795000000000}}`)
	step := json.RawMessage(`{"id":"msg_a","type":"assistant","time":{"created":1795000001000},"content":[{"type":"text","text":"Half of"}]}`)
	for _, msg := range []json.RawMessage{user, step} {
		items, _ := m.Map(pastRec(t, historyMessage, "ses_x", msg))
		got.add(items)
	}
	if tu := got["turn-msg_u"]; tu.Turn == nil || tu.Turn.State != harness.StateRunning {
		t.Fatalf("the turn of a prompt nothing ended is %+v, want running", tu.Turn)
	}
	if st := m.State(); st["working"] != "true" || st["turn"] != "turn-msg_u" {
		t.Fatalf("state %v, want working in the held turn", st)
	}
	if it := got["msg_a-t0"]; it.Assistant == nil || !it.Assistant.Partial || it.TurnID != "turn-msg_u" {
		t.Fatalf("the half text is %+v, want a partial one in the turn", it)
	}
	// The stream goes on: the rest of the text, then the end of the turn.
	for _, r := range []harness.Record{
		rec2(t, "session.text.delta", map[string]any{"sessionID": "ses_x", "assistantMessageID": "msg_a", "ordinal": 0, "delta": " the reply"}),
		rec2(t, "session.text.ended", map[string]any{"sessionID": "ses_x", "assistantMessageID": "msg_a", "ordinal": 0, "text": "Half of the reply"}),
		rec2(t, "session.execution.succeeded", map[string]any{"sessionID": "ses_x"}),
	} {
		items, _ := m.Map(r)
		got.add(items)
	}
	if it := got["msg_a-t0"]; it.Assistant == nil || it.Assistant.Partial || it.Assistant.Text != "Half of the reply" || it.TurnID != "turn-msg_u" {
		t.Errorf("the reply is %+v", it.Assistant)
	}
	if tu := got["turn-msg_u"]; tu.Turn == nil || tu.Turn.State != harness.StateOK || tu.Turn.Ended == nil {
		t.Errorf("the turn is %+v after its execution ended", tu.Turn)
	}
	if st := m.State(); st["working"] != "false" {
		t.Errorf("state after the turn ended: %v", st)
	}
}

// An idle marker says how the turn ended.
func TestAPastIdleMarkerGivesTheTurnItsOutcome(t *testing.T) {
	for outcome, want := range map[string]string{"succeeded": harness.StateOK, "failed": harness.StateFailed, "interrupted": harness.StateInterrupted} {
		m := NewEvents2(harness.Env{Cwd: "/w"})
		got := latest{}
		for _, msg := range []string{
			`{"id":"msg_u","type":"user","text":"Go","time":{"created":1795000000000}}`,
			`{"id":"msg_i","type":"idle","outcome":"` + outcome + `","time":{"created":1795000002000}}`,
		} {
			items, _ := m.Map(pastRec(t, historyMessage, "ses_x", json.RawMessage(msg)))
			got.add(items)
		}
		if tu := got["turn-msg_u"]; tu.Turn == nil || tu.Turn.State != want {
			t.Errorf("outcome %s: turn %+v, want %s", outcome, tu.Turn, want)
		}
	}
}

// A subagent listed in the past, running or done, with what it did. A
// running one is ended by the stream's end of its execution.
func TestPastSubagentsAreShownWithTheirMessages(t *testing.T) {
	m := NewEvents2(harness.Env{Cwd: "/w"})
	got := latest{}
	var ops []harness.Op
	feed := func(r harness.Record) {
		items, o := m.Map(r)
		got.add(items)
		ops = append(ops, o...)
	}
	feed(pastRec(t, historyMessage, "ses_x", json.RawMessage(`{"id":"msg_u","type":"user","text":"Explore","time":{"created":1795000000000}}`)))
	done := map[string]any{"id": "ses_done", "parentID": "ses_x", "agent": "general", "title": "Audit read-only child",
		"time": map[string]any{"created": 1795000001000, "busy": 1795000001100, "idle": 1795000003000}}
	busy := map[string]any{"id": "ses_busy", "parentID": "ses_x", "agent": "general", "title": "Still going",
		"time": map[string]any{"created": 1795000002000, "busy": 1795000002100}}
	other := map[string]any{"id": "ses_other", "parentID": "ses_elsewhere", "title": "Not ours", "time": map[string]any{"created": 1795000002000}}
	for _, c := range []map[string]any{done, busy, other} {
		feed(pastRec(t, historyChild, "ses_x", c))
	}
	feed(pastRec(t, historyMessage, "ses_done", json.RawMessage(`{"id":"msg_d1","type":"assistant","time":{"created":1795000001200,"completed":1795000002900},"content":[{"type":"text","text":"Done reading"}]}`)))
	feed(pastRec(t, historyMessage, "ses_done", json.RawMessage(`{"id":"msg_di","type":"idle","outcome":"succeeded","time":{"created":1795000003000}}`)))
	feed(pastRec(t, historyMessage, "ses_busy", json.RawMessage(`{"id":"msg_b1","type":"assistant","time":{"created":1795000002200},"content":[{"type":"text","text":"Reading"}]}`)))
	feed(pastRec(t, historyMessage, "ses_unknown", json.RawMessage(`{"id":"msg_z","type":"user","text":"Stray","time":{"created":1795000002200}}`)))

	if a := got["agent-ses_done"]; a.Agent == nil || a.Agent.State != harness.StateOK || a.Agent.Ended == nil || a.Agent.Name != "Audit read-only child" || a.Agent.Role != "general" {
		t.Errorf("the finished subagent is %+v", a.Agent)
	}
	if a := got["agent-ses_busy"]; a.Agent == nil || a.Agent.State != harness.StateRunning {
		t.Errorf("the running subagent is %+v", a.Agent)
	}
	if _, ok := got["agent-ses_other"]; ok {
		t.Error("a session of another conversation was shown as a subagent")
	}
	if it := got["msg_d1-t0"]; it.Parent != "agent-ses_done" || it.TurnID != "turn-msg_d1" {
		t.Errorf("the subagent's text is under %q in turn %q", it.Parent, it.TurnID)
	}
	if tu := got["turn-msg_d1"]; tu.Turn == nil || tu.Turn.State != harness.StateOK || tu.Parent != "agent-ses_done" {
		t.Errorf("the finished subagent's turn is %+v under %q", tu.Turn, tu.Parent)
	}
	if _, ok := got["msg_z"]; ok {
		t.Error("a message of an unknown session was shown")
	}
	if len(ops) < 2 {
		t.Errorf("the rows of the subagents: %+v", ops)
	}
	// The stream ends the running one.
	feed(rec2(t, "session.execution.succeeded", map[string]any{"sessionID": "ses_busy"}))
	if a := got["agent-ses_busy"]; a.Agent == nil || a.Agent.State != harness.StateOK {
		t.Errorf("the subagent after its execution ended: %+v", a.Agent)
	}
	if tu := got["turn-msg_b1"]; tu.Turn == nil || tu.Turn.State != harness.StateOK {
		t.Errorf("its turn after its execution ended: %+v", tu.Turn)
	}
	// The main conversation's own turn is unaffected by the subagents.
	if st := m.State(); st["working"] != "true" {
		t.Errorf("state %v, want the held main turn running", st)
	}
	// The same read again adds no subagent.
	if items, _ := m.Map(pastRec(t, historyChild, "ses_x", done)); len(items) != 0 {
		t.Errorf("a subagent already shown was shown again: %+v", items)
	}
}

// The state of one conversation's past is not carried to the next one the
// chat follows (rule 12).
func TestPastTurnsResetWhenTheChatMovesToAnotherConversation(t *testing.T) {
	m := NewEvents2(harness.Env{Cwd: "/w"})
	m.Map(pastRec(t, historyMessage, "ses_a", json.RawMessage(`{"id":"msg_a","type":"user","text":"First","time":{"created":1795000000000}}`)))
	if st := m.State(); st["working"] != "true" {
		t.Fatalf("state %v", st)
	}
	// The terminal moved to another conversation, whose prompt the stream shows.
	m.Map(rec2(t, "session.inbox.enqueued", map[string]any{"sessionID": "ses_b", "inboxID": "msg_b", "item": map[string]any{"type": "user", "payload": map[string]any{"text": "Second"}}}))
	if st := m.State(); st["conversation"] != "ses_b" || st["working"] != "false" {
		t.Fatalf("after the move: %v", st)
	}
	items, _ := m.Map(pastRec(t, historyMessage, "ses_b", json.RawMessage(`{"id":"msg_b0","type":"user","text":"Earlier","time":{"created":1794999999000}}`)))
	if len(items) == 0 || items[0].Turn == nil || items[0].ID != "turn-msg_b0" {
		t.Errorf("a past prompt of the new conversation drew %+v, want a turn of its own", items)
	}
}
