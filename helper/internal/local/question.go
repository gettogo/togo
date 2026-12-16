package local

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
)

// QuestionWaiter is the part of the approvals store that holds a Claude
// AskUserQuestion hook until the phone answers its question item.
type QuestionWaiter interface {
	WaitQuestion(ctx context.Context, sessionID string, prompts []string) (map[string]string, bool)
}

// QuestionWaiterFor holds the hook for one ask, named by Claude's own
// tool_use id, so that only an answer to that ask reaches it.
type QuestionWaiterFor interface {
	WaitQuestionFor(ctx context.Context, sessionID string, prompts []string, tool string) (map[string]string, bool)
}

// question serves local.question: it blocks until the question item is
// answered from the phone, the timeout passes or the hook goes away.
// Without a device to answer it returns at once, so Claude's own dialog
// is the only one.
func (h *Handlers) question(ctx context.Context, raw json.RawMessage) (any, error) {
	var p wire.QuestionParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	id, err := managedID(p.SessionID)
	if err != nil {
		return nil, err
	}
	switch {
	case id == "":
		return nil, invalid("sessionId is required")
	case len(p.Questions) == 0 || len(p.Questions) > wire.MaxQuestions:
		return nil, invalid("1-16 questions")
	case p.TimeoutSec < 1 || p.TimeoutSec > 3600:
		return nil, invalid("timeoutSec must be 1-3600")
	}
	for _, q := range p.Questions {
		if strings.TrimSpace(q) == "" || len(q) > wire.MaxQuestionPrompt {
			return nil, invalid("a question is empty or too long")
		}
	}
	w, ok := h.Approvals.(QuestionWaiter)
	if !ok || (h.Reach != nil && !h.Reach(p.SessionID)) {
		return wire.QuestionResult{Reason: wire.AskTimeout}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(p.TimeoutSec)*time.Second)
	defer cancel()
	var answers map[string]string
	if f, named := w.(QuestionWaiterFor); named {
		answers, ok = f.WaitQuestionFor(ctx, id, p.Questions, h.takeAsk(id, p.Questions))
	} else {
		answers, ok = w.WaitQuestion(ctx, id, p.Questions)
	}
	if !ok {
		return wire.QuestionResult{Reason: wire.AskTimeout}, nil
	}
	return wire.QuestionResult{Answers: answers, Reason: wire.AskAnswered}, nil
}

// askTool is Claude Code's question tool. While it runs, Claude's own
// permission notification is that question's dialog, which the question
// item already shows; no approval opens for it.
const askTool = "AskUserQuestion"

// noteTool records the tool a session is about to run ("" when none).
func (h *Handlers) noteTool(id, tool string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.asking == nil {
		h.asking = map[string]bool{}
	}
	if tool == askTool {
		h.asking[id] = true
	} else {
		delete(h.asking, id)
	}
}

func (h *Handlers) askingQuestion(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.asking[id]
}

// askNote is an AskUserQuestion call a PreToolUse hook named: Claude's
// tool_use id and its question prompts. Claude's PermissionRequest hook
// for the same call does not carry the id; it follows the PreToolUse hook
// of that call with the same questions.
type askNote struct {
	tool    string
	prompts []string
}

// maxAskNotes bounds the asks remembered per session.
const maxAskNotes = 8

// noteAsk remembers the ask a PreToolUse hook payload names.
func (h *Handlers) noteAsk(id string, payload json.RawMessage) {
	var p struct {
		ToolUseID string `json:"tool_use_id"`
		ToolInput struct {
			Questions []struct {
				Question string `json:"question"`
			} `json:"questions"`
		} `json:"tool_input"`
	}
	if len(payload) == 0 || json.Unmarshal(payload, &p) != nil || p.ToolUseID == "" || len(p.ToolInput.Questions) == 0 {
		return
	}
	n := askNote{tool: p.ToolUseID}
	for _, q := range p.ToolInput.Questions {
		n.prompts = append(n.prompts, q.Question)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.asks == nil {
		h.asks = map[string][]askNote{}
	}
	notes := append(h.asks[id], n)
	if len(notes) > maxAskNotes {
		notes = notes[len(notes)-maxAskNotes:]
	}
	h.asks[id] = notes
}

// takeAsk returns the id of the newest ask with these prompts that the
// session's PreToolUse hook named, and forgets it; "" when none did.
func (h *Handlers) takeAsk(id string, prompts []string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	notes := h.asks[id]
	for i := len(notes) - 1; i >= 0; i-- {
		if slices.Equal(notes[i].prompts, prompts) {
			tool := notes[i].tool
			h.asks[id] = append(notes[:i:i], notes[i+1:]...)
			return tool
		}
	}
	return ""
}
