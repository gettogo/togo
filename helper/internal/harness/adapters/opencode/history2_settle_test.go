package opencode

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source/httpsrc"
)

// What a restart can leave open in the past, and how the stream and the
// session objects settle it (#160 review).

const heldPrompt = `{"id":"msg_u","type":"user","text":"Go","time":{"created":1795000000000}}`

func turnsOf(l latest) (n int, open int) {
	for _, it := range l {
		if it.Turn != nil && it.Parent == "" {
			n++
			if it.Turn.State == harness.StateRunning {
				open++
			}
		}
	}
	return n, open
}

func enqueue(t *testing.T, sess, inbox string) harness.Record {
	return rec2(t, "session.inbox.enqueued", map[string]any{"sessionID": sess, "inboxID": inbox,
		"item": map[string]any{"type": "user", "payload": map[string]any{"text": "Go"}}})
}

// The prompt is in the past with no idle marker, and the stream's own start
// of it arrives while the past was read, so it is mapped after. It is one
// turn, and the end of the execution closes it.
func TestAPastPromptThenTheStreamsStartIsOneTurn(t *testing.T) {
	for name, inbox := range map[string]string{"the stream names the prompt as the past does": "msg_u", "the stream names it otherwise": "msg_other"} {
		m := NewEvents2(harness.Env{Cwd: "/w"})
		got := latest{}
		feed := func(r harness.Record) { items, _ := m.Map(r); got.add(items) }
		feed(pastRec(t, historyMessage, "ses_x", json.RawMessage(heldPrompt)))
		feed(enqueue(t, "ses_x", inbox))
		feed(rec2(t, "session.execution.started", map[string]any{"sessionID": "ses_x"}))
		if n, open := turnsOf(got); n != 1 || open != 1 {
			t.Fatalf("%s: %d turns, %d running", name, n, open)
		}
		feed(rec2(t, "session.execution.succeeded", map[string]any{"sessionID": "ses_x"}))
		if n, open := turnsOf(got); n != 1 || open != 0 {
			t.Errorf("%s: after the end, %d turns, %d running", name, n, open)
		}
		if st := m.State(); st["working"] != "false" {
			t.Errorf("%s: state %v", name, st)
		}
	}
}

// The stream's start came first (the stream was followed before the past
// was applied): the past's prompt is in that turn.
func TestTheStreamsStartThenThePastPromptIsOneTurn(t *testing.T) {
	for name, inbox := range map[string]string{"the same id": "msg_u", "another id": "msg_other"} {
		m := NewEvents2(harness.Env{Cwd: "/w"})
		got := latest{}
		feed := func(r harness.Record) { items, _ := m.Map(r); got.add(items) }
		feed(rec2(t, "session.created", map[string]any{"sessionID": "ses_x"}))
		feed(enqueue(t, "ses_x", inbox))
		feed(rec2(t, "session.execution.started", map[string]any{"sessionID": "ses_x"}))
		feed(pastRec(t, historyMessage, "ses_x", json.RawMessage(heldPrompt)))
		feed(rec2(t, "session.execution.succeeded", map[string]any{"sessionID": "ses_x"}))
		if n, open := turnsOf(got); n != 1 || open != 0 {
			t.Errorf("%s: %d turns, %d running", name, n, open)
		}
	}
}

func busyInfo(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile("testdata/v2/2.2.5-session-busy.json")
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	return d.Data
}

// A prompt with no idle marker is a running turn only when the session says
// it is busy: busy after idle (2.2.5-session-busy.json). A session that went
// idle after it last went busy (the server stopped mid-turn, or the end was
// not written) leaves no turn running and the chat not working.
func TestASessionThatIsNotBusyLeavesNoTurnRunning(t *testing.T) {
	for _, tc := range []struct {
		name    string
		idle    int64
		running bool
	}{{"busy as recorded", 1795322207343, true}, {"idle after busy", 1795322219000, false}} {
		m := NewEvents2(harness.Env{Cwd: "/w"})
		got := latest{}
		feed := func(r harness.Record) { items, _ := m.Map(r); got.add(items) }
		feed(pastRec(t, historyMessage, realMain, json.RawMessage(`{"id":"msg_2018b0717001a9E5732DHgCdVv","type":"user","text":"Write","time":{"created":1795322218273}}`)))
		info := busyInfo(t)
		info["time"].(map[string]any)["idle"] = tc.idle
		feed(pastRec(t, historyInfo, realMain, info))
		n, open := turnsOf(got)
		if n != 1 || (open == 1) != tc.running || (m.State()["working"] == "true") != tc.running {
			t.Errorf("%s: %d turns, %d running, state %v", tc.name, n, open, m.State())
		}
	}
}

// A child listed as done whose page has a prompt and no idle marker has no
// turn running under an agent row that says done.
func TestADoneSubagentWithNoIdleMarkerHasNoTurnRunning(t *testing.T) {
	m := NewEvents2(harness.Env{Cwd: "/w"})
	got := latest{}
	feed := func(r harness.Record) { items, _ := m.Map(r); got.add(items) }
	feed(pastRec(t, historyMessage, "ses_x", json.RawMessage(heldPrompt)))
	kid := map[string]any{"id": "ses_c", "parentID": "ses_x", "title": "Kid", "time": map[string]any{"created": 1795000000500, "busy": 1795000000600, "idle": 1795000000900}}
	feed(pastRec(t, historyChild, "ses_x", kid))
	feed(pastRec(t, historyMessage, "ses_c", json.RawMessage(`{"id":"msg_cu","type":"user","text":"sub","time":{"created":1795000000600}}`)))
	feed(pastRec(t, historyChild, "ses_x", kid)) // after its messages
	if tu := got["turn-msg_cu"]; tu.Turn == nil || tu.Turn.State == harness.StateRunning {
		t.Errorf("the done subagent's turn is %+v", tu.Turn)
	}
	// The same record settles a subagent the stream showed as running.
	m = NewEvents2(harness.Env{Cwd: "/w"})
	got = latest{}
	feed = func(r harness.Record) { items, _ := m.Map(r); got.add(items) }
	feed(pastRec(t, historyMessage, "ses_x", json.RawMessage(heldPrompt)))
	feed(rec2(t, "session.created", map[string]any{"sessionID": "ses_c", "parentID": "ses_x", "title": "Kid"}))
	feed(pastRec(t, historyChild, "ses_x", kid))
	if a := got["agent-ses_c"]; a.Agent == nil || a.Agent.State == harness.StateRunning {
		t.Errorf("the subagent the stream showed running is %+v", a.Agent)
	}
}

// The past was read in the middle of a turn, which then ended on the stream.
// The stream breaks off across the end of the next one: the server says the
// session is idle, and that turn is the one that ended.
func TestAnIdleSessionEndsTheTurnTheStreamLostNotThePastsOne(t *testing.T) {
	m := NewEvents2(harness.Env{Cwd: "/w"})
	got := latest{}
	feed := func(r harness.Record) { items, _ := m.Map(r); got.add(items) }
	feed(pastRec(t, historyMessage, "ses_x", json.RawMessage(heldPrompt)))
	feed(pastRec(t, historyInfo, "ses_x", map[string]any{"id": "ses_x", "time": map[string]any{"created": 1795000000000, "busy": 1795000000100}}))
	feed(rec2(t, "session.execution.succeeded", map[string]any{"sessionID": "ses_x"}))
	feed(enqueue(t, "ses_x", "msg_b"))
	feed(rec2(t, "session.execution.started", map[string]any{"sessionID": "ses_x"}))
	if n, open := turnsOf(got); n != 2 || open != 1 {
		t.Fatalf("before the loss: %d turns, %d running", n, open)
	}
	feed(harness.Record{Source: "events", Data: json.RawMessage(`{"type":"` + httpsrc.Reconnected + `"}`)})
	feed(pastRec(t, historyInfo, "ses_x", map[string]any{"id": "ses_x", "outcome": "succeeded",
		"time": map[string]any{"created": 1795000000000, "busy": 1795000000500, "idle": 1795000000900}}))
	if n, open := turnsOf(got); n != 2 || open != 0 {
		t.Errorf("after it: %d turns, %d running", n, open)
	}
	if tu := got["turn-msg_b"]; tu.Turn == nil || tu.Turn.State != harness.StateOK {
		t.Errorf("the turn the stream lost is %+v", tu.Turn)
	}
}

// The stream was down at the end of a turn, and the next prompt and its start
// are the first it tells after it came back. The next turn runs, holds its
// prompt, and ends on its own; the one before is over.
func TestAStartAfterAMissedEndIsANewTurn(t *testing.T) {
	m := NewEvents2(harness.Env{Cwd: "/w"})
	got := latest{}
	feed := func(r harness.Record) { items, _ := m.Map(r); got.add(items) }
	start := rec2(t, "session.execution.started", map[string]any{"sessionID": "ses_x"})
	feed(rec2(t, "session.created", map[string]any{"sessionID": "ses_x"}))
	feed(enqueue(t, "ses_x", "msg_a"))
	feed(start)
	feed(harness.Record{Source: "events", Data: json.RawMessage(`{"type":"` + httpsrc.Reconnected + `"}`)})
	feed(enqueue(t, "ses_x", "msg_b"))
	if m.TurnRead("msg_b") {
		t.Fatal("the still-open turn before the gap claimed the next prompt")
	}
	feed(start)
	if !m.TurnRead("msg_b") {
		t.Fatal("the new start did not take its prompt")
	}
	st := m.State()
	if n, open := turnsOf(got); n != 2 || open != 1 || st["working"] != "true" || st["turn"] != "turn-msg_b" {
		t.Fatalf("%d turns, %d running, state %v", n, open, st)
	}
	if got["turn-msg_a"].Turn.State == harness.StateRunning || got["msg_b"].TurnID != "turn-msg_b" || got["msg_a"].TurnID != "turn-msg_a" {
		t.Errorf("the turn before %+v, the prompts in %q and %q", got["turn-msg_a"].Turn, got["msg_a"].TurnID, got["msg_b"].TurnID)
	}
	feed(rec2(t, "session.execution.succeeded", map[string]any{"sessionID": "ses_x"}))
	if n, open := turnsOf(got); n != 2 || open != 0 || m.State()["working"] != "false" {
		t.Errorf("after the end: %d turns, %d running, state %v", n, open, m.State())
	}
}
