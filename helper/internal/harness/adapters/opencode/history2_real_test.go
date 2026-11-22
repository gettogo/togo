package opencode

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// Answers recorded from a real `opencode serve` 2.2.5 (testdata/v2/2.2.5-*):
// a session whose first prompt started one subagent and whose second prompt
// was interrupted.

func recorded225(t *testing.T, name string) []json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile("testdata/v2/2.2.5-" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	// Newest first; the adapter's `items` reverses it.
	for i, j := 0, len(page.Data)-1; i < j; i, j = i+1, j-1 {
		page.Data[i], page.Data[j] = page.Data[j], page.Data[i]
	}
	return page.Data
}

const (
	realMain  = "ses_dfe75890affeSjUmKQbLI1s6E7"
	realChild = "ses_dfe75435bffe3Zc5BPMhdowugD"
	// The child's prompt. No recording in the repo pairs a stream inboxID with
	// the id of the message it became; the mapper assumes they are the same
	// (TestTheStreamsStartThenThePastPromptIsOneTurn holds for either).
	realChildPrompt = "msg_2018abca8002PtlQn710HH99Dt"
)

// A chat that saw a subagent on the stream and then reads the past shows one
// turn item for it. The test assumes the stream's inbox id is the prompt's
// message id; the mapper does not depend on it.
func TestARealSubagentSeenOnTheStreamAndInThePastIsOneTurn(t *testing.T) {
	m := NewEvents2(harness.Env{Cwd: "/home/user/proj"})
	got := latest{}
	feed := func(r harness.Record) {
		items, _ := m.Map(r)
		got.add(items)
	}
	feed(rec2(t, "session.created", map[string]any{"sessionID": realMain}))
	feed(rec2(t, "session.created", map[string]any{"sessionID": realChild, "parentID": realMain, "title": "Read note.txt", "agent": "general"}))
	feed(rec2(t, "session.inbox.enqueued", map[string]any{"sessionID": realChild, "inboxID": realChildPrompt,
		"item": map[string]any{"type": "user", "payload": map[string]any{"text": "Read it"}}}))
	feed(rec2(t, "session.execution.started", map[string]any{"sessionID": realChild}))
	var child map[string]any
	for _, raw := range recorded225(t, "children") {
		_ = json.Unmarshal(raw, &child)
	}
	feed(pastRec(t, historyChild, realMain, child))
	for _, msg := range recorded225(t, "child-messages") {
		feed(pastRec(t, historyMessage, realChild, msg))
	}
	turns := 0
	for _, it := range got {
		if it.Turn != nil && it.Parent == "agent-"+realChild {
			turns++
			if it.ID != "turn-"+realChildPrompt || it.Turn.State != harness.StateOK || it.Turn.Ended == nil {
				t.Errorf("the subagent's turn is %s %+v", it.ID, it.Turn)
			}
		}
	}
	if turns != 1 {
		t.Errorf("%d turn items for the subagent, want 1", turns)
	}
	if a := got["agent-"+realChild]; a.Agent == nil || a.Agent.State != harness.StateOK || a.Agent.Name != "Read note.txt" || a.Agent.Role != "general" || a.Agent.Ended == nil {
		t.Errorf("the subagent is %+v", a.Agent)
	}
}

// The recorded past of the whole session: the interrupted turn ends as
// interrupted and says so, as the stream does; the turn before it ended ok.
func TestARealInterruptedTurnIsShownAsInterrupted(t *testing.T) {
	m := NewEvents2(harness.Env{Cwd: "/home/user/proj"})
	got := latest{}
	for _, msg := range recorded225(t, "after-interrupt") {
		items, _ := m.Map(pastRec(t, historyMessage, realMain, msg))
		got.add(items)
	}
	states := map[string]string{}
	notices := 0
	for _, it := range got {
		if it.Turn != nil {
			states[it.ID] = it.Turn.State
		}
		if it.Notice != nil && it.Notice.Code == harness.NoticeInterrupted {
			notices++
			if it.TurnID != "turn-msg_2018b0717001a9E5732DHgCdVv" {
				t.Errorf("the notice is in turn %q", it.TurnID)
			}
		}
	}
	if states["turn-msg_2018aa28f001XRehzEMhuuwSqJ"] != harness.StateOK || states["turn-msg_2018b0717001a9E5732DHgCdVv"] != harness.StateInterrupted {
		t.Errorf("turn states %v", states)
	}
	if notices != 1 {
		t.Errorf("%d interrupted notices, want 1", notices)
	}
	if st := m.State(); st["working"] != "false" {
		t.Errorf("state %v", st)
	}
}

// A message still being made, as polled while it streamed: its time has only
// `created`, and its reasoning part is empty and has no end time. The turn
// runs, and the stream's deltas fill the part in.
func TestARealMessageStillBeingMadeKeepsItsPartsForTheStream(t *testing.T) {
	m := NewEvents2(harness.Env{Cwd: "/home/user/proj"})
	got := latest{}
	for _, msg := range recorded225(t, "midstream") {
		items, _ := m.Map(pastRec(t, historyMessage, realMain, msg))
		got.add(items)
	}
	const prompt = "turn-msg_2018b0717001a9E5732DHgCdVv"
	if tu := got[prompt]; tu.Turn == nil || tu.Turn.State != harness.StateRunning {
		t.Fatalf("the turn of the message being made is %+v", tu.Turn)
	}
	if st := m.State(); st["working"] != "true" || st["turn"] != prompt {
		t.Fatalf("state %v", st)
	}
	items, _ := m.Map(rec2(t, "session.reasoning.delta", map[string]any{"sessionID": realMain, "assistantMessageID": "msg_2018b0728001UXg01cFfrd326U", "ordinal": 0, "delta": "The user wants"}))
	got.add(items)
	if it := got["msg_2018b0728001UXg01cFfrd326U-r0"]; it.Thinking == nil || !it.Thinking.Partial || it.TurnID != prompt {
		t.Errorf("the stream's first words of the part: %+v", it)
	}
}
