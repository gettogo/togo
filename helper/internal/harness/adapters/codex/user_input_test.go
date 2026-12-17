package codex

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

func TestUserInputPreservesTheWholeValue(t *testing.T) {
	params := json.RawMessage(`{"questions":[{"id":"note","question":"Why?"},{"id":"pick","question":"Which?","options":[{"label":"  A  "}]}]}`)
	args := map[string]json.RawMessage{"answers": json.RawMessage(`{"note":["  First\nlast\t "],"pick":["  A  "]}`)}
	reply, err := answerUserInput(params, args)
	if err != nil || string(reply) != `{"answers":{"note":{"answers":["  First\nlast\t "]},"pick":{"answers":["  A  "]}}}` {
		t.Fatal("a typed reply or a selected label changed")
	}
	args["answers"] = json.RawMessage(`{"note":[" \t\n"],"pick":["  A  "]}`)
	if reply, err := answerUserInput(params, args); err != errAnswer || reply != nil {
		t.Fatal("a blank field produced a partial reply")
	}
}

func TestUserInputNeverAnswersOnlyTheVisiblePrefix(t *testing.T) {
	var fields []string
	for i := range harness.MaxQuestions {
		fields = append(fields, `{"id":"q`+strconv.Itoa(i)+`","question":"Why?"}`)
	}
	for _, tc := range []struct {
		name, fields string
		shown        int
		live         bool
	}{
		{"at limit", strings.Join(fields, ","), harness.MaxQuestions, true},
		{"over limit", strings.Join(fields, ",") + `,{"id":"extra","question":"And?"}`, harness.MaxQuestions, false},
		{"duplicate key", fields[0] + "," + fields[0], 2, false},
		{"missing key", fields[0] + `,{"question":"And?"}`, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := NewAppServer(harness.Env{SessionID: "s_form"})
			params := `{"threadId":"t","turnId":"turn-1","itemId":"ask-1","questions":[` + tc.fields + `]}`
			items, ops := mapJSON(t, app, `{"id":7,"method":"item/tool/requestUserInput","params":`+params+`}`)
			if len(items) != 1 || items[0].Question == nil || len(items[0].Question.Questions) != tc.shown ||
				len(ops) != 1 || ops[0].Row == nil {
				t.Fatal("lost the question or its waiting row")
			}
			q, row := items[0].Question, ops[0].Row
			if (q.Answerable == nil || *q.Answerable) != tc.live || (len(row.Actions) != 0) != tc.live {
				t.Fatal("wrong answer availability")
			}
			if !tc.live {
				if row.Open == nil || row.Open.Kind != harness.OpenTerminal {
					t.Fatal("no terminal fallback")
				}
				reply, err := answerUserInput(json.RawMessage(params), map[string]json.RawMessage{"answers": json.RawMessage(`{"q0":["yes"]}`)})
				if err != errAnswer || reply != nil {
					t.Fatal("direct action answered the prefix")
				}
			}
		})
	}
}
