package codex

import (
	"encoding/json"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// A finished Codex turn leaves nothing of its own open: the asks and
// approvals of the turn that ended are closed the way dropQuestions
// closes them for a lost connection, and only those - another turn's
// open request survives.

func turnCloseMapper(t *testing.T) *AppServer {
	t.Helper()
	return NewAppServer(harness.Env{SessionID: "s_turnclose"})
}

func mapJSON(t *testing.T, m *AppServer, frame string) ([]harness.Item, []harness.Op) {
	t.Helper()
	items, ops := m.Map(harness.Record{Data: json.RawMessage(frame)})
	return items, ops
}

const turnCloseAsk = `{"id":7,"method":"item/tool/requestUserInput","params":{"threadId":"t","turnId":"turn-1","itemId":"ask-1","questions":[{"id":"q","header":"Direction","question":"Which way?","options":[{"label":"East"},{"label":"West"}]}]}}`

// turnCloseApproval is a command approval request of another turn: its
// open request must survive the end of turn-1.
const turnCloseApproval = `{"id":8,"method":"item/commandExecution/requestApproval","params":{"threadId":"t","turnId":"turn-2","itemId":"exec-1","reason":null,"availableDecisions":["accept","acceptForSession","decline"]}}`

func turnCloseCompleted(status string) string {
	var frame string
	if status == "failed" {
		frame = `{"method":"turn/completed","params":{"threadId":"t","turn":{"id":"turn-1","status":"failed","error":null}}}`
	} else {
		frame = `{"method":"turn/completed","params":{"threadId":"t","turn":{"id":"turn-1","status":"` + status + `"}}}`
	}
	return frame
}

// turnCloseEnds reports the turn end's output: whether it closed the
// turn-1 ask (an answered copy of it plus its Needs row removal) and
// touched nothing else of the other turn's request.
func turnCloseEnds(t *testing.T, items []harness.Item, ops []harness.Op) {
	t.Helper()
	var closed *harness.Item
	removes := 0
	for _, x := range items {
		if x.ID == "rq-7" {
			y := x
			closed = &y
		}
		if x.ID != "rq-7" && x.Question != nil {
			t.Fatalf("the turn end touched another request: %+v", x)
		}
	}
	for _, op := range ops {
		if op.Op == harness.OpRemove && op.Section == harness.SectionNeeds {
			removes++
			if op.ID != "rq-7" {
				t.Fatalf("the turn end removed another row: %+v", op)
			}
		}
	}
	if closed == nil || closed.Question == nil || closed.Question.Answered == nil {
		t.Fatalf("the ended turn left its ask open: items %+v ops %+v", items, ops)
	}
	if len(closed.Question.Questions) != 1 {
		t.Fatalf("closed question %+v", closed.Question)
	}
	if _, ok := closed.Question.Answered["q"]; !ok {
		t.Fatalf("closed question answers no question id: %+v", closed.Question.Answered)
	}
	if removes != 1 {
		t.Fatalf("want exactly one Needs removal, got %d: %+v", removes, ops)
	}
}

func TestTurnCompletedClosesOpenAsk(t *testing.T) {
	m := turnCloseMapper(t)
	items, ops := mapJSON(t, m, turnCloseAsk)
	if len(items) != 1 || items[0].ID != "rq-7" || items[0].Question == nil || items[0].Question.Answered != nil {
		t.Fatalf("ask did not open: %+v %+v", items, ops)
	}
	mapJSON(t, m, turnCloseApproval)
	items, ops = mapJSON(t, m, turnCloseCompleted("completed"))
	turnCloseEnds(t, items, ops)
	// The other turn's approval is still open: closing it still works.
	items, ops = mapJSON(t, m, `{"method":"serverRequest/resolved","params":{"requestId":8}}`)
	if len(items) != 1 || items[0].ID != "rq-8" || items[0].Question == nil || items[0].Question.Answered == nil {
		t.Fatalf("the other turn's request was disturbed by the turn end: %+v %+v", items, ops)
	}
}

func TestTurnCompletedInterruptedClosesOpenAsk(t *testing.T) {
	m := turnCloseMapper(t)
	mapJSON(t, m, turnCloseAsk)
	mapJSON(t, m, turnCloseApproval)
	items, ops := mapJSON(t, m, turnCloseCompleted("interrupted"))
	turnCloseEnds(t, items, ops)
}

func TestTurnCompletedFailedClosesOpenAsk(t *testing.T) {
	m := turnCloseMapper(t)
	mapJSON(t, m, turnCloseAsk)
	mapJSON(t, m, turnCloseApproval)
	items, ops := mapJSON(t, m, turnCloseCompleted("failed"))
	turnCloseEnds(t, items, ops)
}

// A resolved request before the turn end changes nothing: the close must
// not double-answer, not corrupt, not re-emit. The turn end emits only
// the turn item itself.
func TestTurnCompletedAfterResolvedChangesNothing(t *testing.T) {
	m := turnCloseMapper(t)
	items, _ := mapJSON(t, m, turnCloseAsk)
	if len(items) != 1 || items[0].ID != "rq-7" {
		t.Fatalf("ask did not open: %+v", items)
	}
	items, ops := mapJSON(t, m, `{"method":"serverRequest/resolved","params":{"requestId":7}}`)
	if len(items) != 1 || items[0].Question == nil || items[0].Question.Answered == nil {
		t.Fatalf("resolved did not close the ask: %+v %+v", items, ops)
	}
	if len(ops) != 1 || ops[0].Op != harness.OpRemove || ops[0].ID != "rq-7" {
		t.Fatalf("resolved ops %+v", ops)
	}
	items, ops = mapJSON(t, m, turnCloseCompleted("completed"))
	for _, x := range items {
		if x.Question != nil {
			t.Fatalf("the turn end re-emitted a question after resolved: %+v", x)
		}
	}
	for _, op := range ops {
		if op.Section == harness.SectionNeeds {
			t.Fatalf("the turn end touched Needs after resolved: %+v", op)
		}
	}
}

// A resolved arriving after the turn end is harmless: no panic, no
// second close effect.
func TestResolvedAfterTurnCompletedIsHarmless(t *testing.T) {
	m := turnCloseMapper(t)
	mapJSON(t, m, turnCloseAsk)
	items, ops := mapJSON(t, m, turnCloseCompleted("completed"))
	turnCloseEnds(t, items, ops)
	items, ops = mapJSON(t, m, `{"method":"serverRequest/resolved","params":{"requestId":7}}`)
	if len(items) != 0 || len(ops) != 0 {
		t.Fatalf("the late resolved produced output: %+v %+v", items, ops)
	}
}
