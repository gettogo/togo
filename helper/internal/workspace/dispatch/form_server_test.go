package dispatch

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// Exercise the full answer route against the stand-in app-server. The
// request number, occurrence and questions have all crossed the reader,
// engine and live waiting set before the workspace records the request.
func TestFormAnswerReachesTheCodexServerOnce(t *testing.T) {
	env := support.NewEnv(t, 10*time.Minute)
	_, err := sessiongen.Write(env.Home, &sessiongen.Codex{}, sessiongen.Script{Seed: 83, Start: time.Now().UTC(), Gap: time.Millisecond, Cwd: env.Cwd, Turns: []sessiongen.Turn{{Say: 20}}})
	if err != nil {
		t.Fatal(err)
	}
	rig := env.RigWith(t, enginetest.Options{ID: answerSession, Agent: "codex", NoRedact: true})
	server := rig.Codex()
	support.SettleUntil(rig, 1)
	rig.SettleUntil(support.Quick, func(enginetest.State) bool { return len(server.CallsOf("thread/resume")) > 0 && server.Conns() > 0 })
	ask := sessiongen.CodexAsk(719, server.Main(), "u1", "input", "which", "Shop", "Which?", "Local", "Remote")
	params := ask["params"].(map[string]any)
	params["questions"] = append(params["questions"].([]any), map[string]any{"id": "why", "question": "Why?", "isOther": true, "options": []any{}})
	server.Append(ask)
	var pending engine.WaitingRequest
	rig.SettleUntil(support.Quick, func(enginetest.State) bool {
		w, _ := rig.Engine.Waiting(rig.ID)
		for _, p := range w.Requests {
			if p.ID == "rq-719" {
				pending = p
				return true
			}
		}
		return false
	})
	it := pending.Item
	if pending.FormAdapter != "codex" || it.Question == nil || it.Question.Occurrence == "" || len(it.Question.Questions) != 2 {
		t.Fatalf("the pending server form has no route, adapter=%q", pending.FormAdapter)
	}
	r := newAnswerRig(t, "live")
	r.svc.SetAnswers(r.apr, rig.Engine)
	r.roster.set(Binding{terminal.Binding{Incarnation: answerProcess, ConversationID: "chat", Generation: "g", SessionID: answerSession, Agent: "codex", Availability: "online", OpenRequests: []string{it.ID}}})
	if err = r.db.RecordReading(t.Context(), store.Reading{ConversationID: "chat", Feed: "asked", Identity: "a1", From: 1, To: 2,
		Requests: []store.RequestUpdate{{Native: it.ID, RunNative: "u1", Occurrence: it.Question.Occurrence, Question: "Which?", Action: workspace.Action{Kind: "question", Target: "shop"},
			Choices: []workspace.Choice{{ID: "Local", Label: "Local"}, {ID: "Remote", Label: "Remote"}}, Form: terminal.QuestionForm(it.Question.Questions), State: "open", ResponseMode: "live"}},
		Messages: []store.SourceMessage{{Key: it.ID, Author: "agent", State: "complete", RequestNative: it.ID, RunNative: "u1", Item: &it}},
	}); err != nil {
		t.Fatal(err)
	}
	q := r.find(t, it.ID)
	in := store.Answer{ConversationID: "chat", Generation: "g", RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev,
		Answers: &[]workspace.FieldAnswer{{QuestionID: "which", OptionIDs: []string{"Local"}}, {QuestionID: "why", Text: " keep spaces "}}}
	wantState(t, r.submit(t, "both", in), "accepted", "")
	wantState(t, r.submit(t, "both", in), "accepted", "")
	rig.SettleUntil(support.Quick, func(enginetest.State) bool { return len(server.Replies()) > 0 })
	replies := server.Replies()
	if len(replies) != 1 || string(replies[0].ID) != "719" || string(replies[0].Params) != `{"answers":{"which":{"answers":["Local"]},"why":{"answers":[" keep spaces "]}}}` {
		t.Fatalf("expected one complete reply to 719, got %d replies", len(replies))
	}
}
