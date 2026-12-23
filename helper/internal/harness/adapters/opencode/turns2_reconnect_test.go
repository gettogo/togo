package opencode

import (
	"encoding/json"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source/httpsrc"
)

// The server's reply about a lost turn and the stream's start of a new
// one travel separately. The reply can still see the gap between them,
// or already see the new execution before the stream delivers its start.
func TestSettleBetweenTheNewPromptAndItsStart(t *testing.T) {
	for _, tc := range []struct {
		name   string
		idle   int64
		before bool
	}{
		{"idle after the old turn", 1795322219000, false},
		{"busy on the new turn", 1795322207343, false},
		{"busy before the prompt arrives", 1795322207343, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewEvents2(harness.Env{Cwd: "/w"})
			got := latest{}
			feed := func(r harness.Record) { items, _ := m.Map(r); got.add(items) }
			start := rec2(t, "session.execution.started", map[string]any{"sessionID": realMain})
			feed(enqueue(t, realMain, "msg_a"))
			feed(start)
			feed(harness.Record{Source: "events", Data: json.RawMessage(`{"type":"` + httpsrc.Reconnected + `"}`)})
			info := busyInfo(t)
			info["time"].(map[string]any)["idle"] = tc.idle
			if tc.before {
				feed(pastRec(t, historyInfo, realMain, info))
			}
			feed(enqueue(t, realMain, "msg_b"))
			if !tc.before {
				feed(pastRec(t, historyInfo, realMain, info))
			}
			feed(start)
			st := m.State()
			if n, open := turnsOf(got); n != 2 || open != 1 || st["working"] != "true" || st["turn"] != "turn-msg_b" ||
				got["msg_a"].TurnID != "turn-msg_a" || got["msg_b"].TurnID != "turn-msg_b" {
				t.Fatalf("%d turns, %d running, current %q, prompts in %q and %q", n, open, st["turn"], got["msg_a"].TurnID, got["msg_b"].TurnID)
			}
			feed(rec2(t, "session.execution.succeeded", map[string]any{"sessionID": realMain}))
			if n, open := turnsOf(got); n != 2 || open != 0 || m.State()["working"] != "false" {
				t.Errorf("after the end: %d turns, %d running", n, open)
			}
		})
	}
}

// A successful HTTP response is not evidence that this execution ended
// without the right session and a time at which it became idle.
func TestASettleNeedsTheLostSessionAndItsIdleTime(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   string
		time any
	}{
		{"other session", "ses_other", map[string]any{"busy": 1795322218266, "idle": 1795322219000}},
		{"missing identity", "", map[string]any{"busy": 1795322218266, "idle": 1795322219000}},
		{"null time", realMain, nil},
		{"no activity clocks", realMain, map[string]any{"created": 1795322181441, "updated": 1795322181441}},
		{"null idle", realMain, map[string]any{"idle": nil}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewEvents2(harness.Env{Cwd: "/w"})
			got := latest{}
			feed := func(r harness.Record) { items, _ := m.Map(r); got.add(items) }
			feed(enqueue(t, realMain, "msg_a"))
			feed(rec2(t, "session.execution.started", map[string]any{"sessionID": realMain}))
			feed(harness.Record{Source: "events", Data: json.RawMessage(`{"type":"` + httpsrc.Reconnected + `"}`)})
			feed(pastRec(t, historyInfo, realMain, map[string]any{"id": tc.id, "time": tc.time}))
			if n, open := turnsOf(got); n != 1 || open != 1 {
				t.Fatalf("unrelated or incomplete session ended the lost turn: %d turns, %d running", n, open)
			}
			feed(rec2(t, "session.execution.failed", map[string]any{"sessionID": realMain}))
			if turn := got["turn-msg_a"].Turn; turn == nil || turn.State != harness.StateFailed {
				t.Fatalf("lost the actual failure: %+v", turn)
			}
		})
	}
}

// A later start establishes that the previous execution ended. It says
// nothing about whether the previous attempt at a retry succeeded.
func TestAMissedEndDoesNotReportRetryRecovery(t *testing.T) {
	m := NewEvents2(harness.Env{Cwd: "/w"})
	start := rec2(t, "session.execution.started", map[string]any{"sessionID": realMain})
	m.Map(enqueue(t, realMain, "msg_a"))
	m.Map(start)
	retry, _ := m.Map(rec2(t, "session.retry.scheduled", map[string]any{"sessionID": realMain, "attempt": 1}))
	if len(retry) != 1 || retry[0].ID != "retry-turn-msg_a" {
		t.Fatal("missing first retry")
	}
	m.Map(harness.Record{Source: "events", Data: json.RawMessage(`{"type":"` + httpsrc.Reconnected + `"}`)})
	m.Map(enqueue(t, realMain, "msg_b"))
	items, _ := m.Map(start)
	for _, it := range items {
		if it.Notice != nil && it.Notice.Code == "retried" {
			t.Error("inferred recovery from a new start", it.Notice.Text)
		}
	}
}
