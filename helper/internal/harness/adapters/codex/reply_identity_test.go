package codex

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source/rpc"
)

func TestReplyIdentitySurvivesAnotherConnection(t *testing.T) {
	command := strings.NewReplacer(`"id":8`, `"id":7`, "turn-2", "turn-1", "exec-1", "ask-1",
		`"reason":null`, `"command":"private text"`).Replace(turnCloseApproval)
	cases := []struct{ name, frame string }{
		{"input", turnCloseAsk},
		{"another input", strings.Replace(turnCloseAsk, "ask-1", "ask-2", 1)},
		{"input without item", strings.Replace(turnCloseAsk, `"itemId":"ask-1",`, "", 1)},
		{"command", command},
		{"file", strings.Replace(command, "commandExecution", "fileChange", 1)},
		{"permissions", strings.Replace(command, "commandExecution", "permissions", 1)},
		{"another item", strings.Replace(command, "ask-1", "ask-2", 1)},
		{"another thread", strings.Replace(command, `"t"`, `"t2"`, 1)},
		{"another turn", strings.Replace(command, "turn-1", "turn-2", 1)},
		{"first approval", strings.Replace(command, `"command":`, `"approvalId":"a","command":`, 1)},
		{"second approval", strings.Replace(command, `"command":`, `"approvalId":"b","command":`, 1)},
		{"without item", strings.Replace(command, `"itemId":"ask-1",`, "", 1)},
	}
	seen := map[string]string{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := turnCloseMapper(t)
			read := func(frame, occurrence string, at time.Time) *harness.QuestionBody {
				t.Helper()
				items, _ := app.Map(harness.Record{Data: json.RawMessage(frame), RequestOccurrence: occurrence, At: at})
				for _, it := range items {
					if it.Question != nil {
						return it.Question
					}
				}
				t.Fatal("missing question")
				return nil
			}
			first := read(tc.frame, "one", t0)
			key := first.ReplyIdentity
			if key == "" || strings.Contains(key, "private text") || strings.Contains(key, "Which way?") {
				t.Fatal("missing identity or included the content of the ask")
			}
			if other, found := seen[key]; found {
				t.Fatalf("shared a reply identity with %s", other)
			}
			seen[key] = tc.name
			dropped := read(`{"method":"`+rpc.MethodClosed+`"}`, "", t0)
			if !dropped.ReplyDisconnected || dropped.ReplyIdentity != key || len(dropped.Answered) == 0 || first.ReplyDisconnected {
				t.Fatal("disconnect should close the live ask without settling the reply")
			}
			frame := strings.Replace(tc.frame, `"id":7`, `"id":89`, 1)
			next := read(frame, "two", t0.Add(time.Minute))
			if next.ReplyIdentity != key || next.Occurrence != "two" || next.ReplyDisconnected || len(next.Answered) != 0 {
				t.Fatal("new transport lost the native ask or reused its live pin")
			}
			closed := read(`{"method":"serverRequest/resolved","params":{"requestId":89}}`, "", t0.Add(time.Minute))
			if closed.ReplyDisconnected || closed.ReplyIdentity != key || len(closed.Answered) == 0 {
				t.Fatal("server resolution should settle the native ask")
			}
		})
	}
}

func TestTurnEndSettlesTheReply(t *testing.T) {
	app := turnCloseMapper(t)
	open, _ := mapJSON(t, app, turnCloseAsk)
	end, _ := mapJSON(t, app, turnCloseCompleted("completed"))
	if len(open) == 0 || open[0].Question == nil || len(end) == 0 || end[0].Question == nil {
		t.Fatal("missing open or closed ask")
	}
	q := end[0].Question
	if q.ReplyIdentity == "" || q.ReplyIdentity != open[0].Question.ReplyIdentity || q.ReplyDisconnected || len(q.Answered) == 0 {
		t.Fatal("the end of the turn should settle the native ask")
	}
}
