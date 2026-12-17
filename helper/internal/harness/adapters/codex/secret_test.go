package codex

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// The first question alone would be answerable. A later private field
// keeps the whole request in the terminal, including the first question.
const mixedSecretRequest = `{"id":7,"method":"item/tool/requestUserInput","params":{
	"threadId":"t","turnId":"turn-1","itemId":"ask-1","questions":[
		{"id":"scope","question":"Which scope?","options":[{"label":"Local"}]},
		{"id":"private","question":"Enter a private value","isSecret":true,"isOther":true,
		 "options":[{"label":"omit-me-label","description":"omit-me-detail"}],
		 "default":"omit-me-default","value":"omit-me-value"}
	]}}`

func TestSecretRequestStaysInTerminal(t *testing.T) {
	for name, end := range map[string]string{
		"resolved":     `{"method":"serverRequest/resolved","params":{"requestId":7,"answers":{"private":["omit-me-result"]}}}`,
		"disconnected": `{"method":"rpc/closed"}`,
		"interrupted":  turnCloseCompleted("interrupted"),
	} {
		t.Run(name, func(t *testing.T) {
			m := NewAppServer(harness.Env{SessionID: "s_private"})
			items, ops := mapJSON(t, m, mixedSecretRequest)
			checkPrivateQuestion(t, items, ops, false)
			if len(ops) != 1 || ops[0].Section != harness.SectionNeeds || ops[0].Op != harness.OpUpsert ||
				ops[0].Row == nil || len(ops[0].Row.Actions) != 0 {
				t.Fatal("want one waiting row without actions")
			}
			items, ops = mapJSON(t, m, end)
			checkPrivateQuestion(t, items, ops, true)
			if len(ops) != 1 || ops[0].Section != harness.SectionNeeds || ops[0].Op != harness.OpRemove || ops[0].ID != "rq-7" {
				t.Fatal("the private request left its waiting row behind")
			}
			items, ops = mapJSON(t, m, turnCloseAsk)
			if len(items) != 1 || items[0].Question == nil || items[0].Question.Answerable != nil ||
				len(ops) != 1 || ops[0].Row == nil || len(ops[0].Row.Actions) != 1 || ops[0].Row.Actions[0].ID != harness.ActionAnswer {
				t.Fatal("the next ordinary request reusing the ID must be answerable")
			}
		})
	}
}

func checkPrivateQuestion(t *testing.T, items []harness.Item, ops []harness.Op, closed bool) {
	t.Helper()
	data, err := json.Marshal([]any{items, ops})
	if err != nil || bytes.Contains(data, []byte("omit-me-")) {
		t.Fatal("private values must stay out of items and rows")
	}
	for _, item := range items {
		q := item.Question
		if item.ID != "rq-7" || q == nil {
			continue
		}
		if q.Answerable == nil || *q.Answerable || len(q.Questions) != 2 || q.Questions[0].Secret ||
			len(q.Questions[0].Options) != 1 {
			t.Fatal("the entire mixed request must remain visible and read-only")
		}
		field := q.Questions[1]
		if !field.Secret || field.Prompt != "Enter a private value" || len(field.Options) != 0 || len(field.Default) != 0 {
			t.Fatal("only the prompt and secret marker should describe the private field")
		}
		if !closed && q.Answered != nil {
			t.Fatal("new request is already closed")
		}
		if closed {
			for _, id := range []string{"scope", "private"} {
				if values, ok := q.Answered[id]; !ok || len(values) != 0 {
					t.Fatal("closure should record no values")
				}
			}
		}
		return
	}
	t.Fatal("missing question item")
}

func TestAnswerUserInputRefusesEvenWhenSecretIsSkipped(t *testing.T) {
	var request msg
	if err := json.Unmarshal([]byte(mixedSecretRequest), &request); err != nil {
		t.Fatal(err)
	}
	for _, answers := range []string{`{"scope":["Local"]}`, `{"scope":["Local"],"private":["omit-me-input"]}`} {
		reply, err := answerUserInput(request.Params, map[string]json.RawMessage{"answers": json.RawMessage(answers)})
		if err != errAnswer || reply != nil {
			t.Fatal("direct reply to a private request must be refused without a payload")
		}
	}
}

func TestOccurrenceIsPrivateAndChangesOnRequestNumberReuse(t *testing.T) {
	app := NewAppServer(harness.Env{SessionID: "s_occurrence"})
	first, _ := mapJSON(t, app, mixedSecretRequest)
	id := first[0].Question.Occurrence
	closed, _ := mapJSON(t, app, `{"method":"serverRequest/resolved","params":{"requestId":7}}`)
	second, _ := mapJSON(t, app, mixedSecretRequest)
	if id == "" || closed[0].Question.Occurrence != id || second[0].Question.Occurrence == id {
		t.Fatal("number reuse must get a new private marker")
	}
	data, err := json.Marshal(first)
	if err != nil || bytes.Contains(data, []byte(id)) {
		t.Fatal("marker escaped the helper")
	}
}
