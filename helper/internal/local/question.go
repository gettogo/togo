package local

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"slices"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/wire"
)

// QuestionWaiter is the part of the approvals store that holds a Claude
// AskUserQuestion hook until the phone answers its question item.
type QuestionWaiter interface {
	WaitQuestion(ctx context.Context, sessionID string, prompts []string) ([]string, bool)
}

// QuestionWaiterFor holds the hook for one ask, named by Claude's own
// tool_use id, so that only an answer to that ask reaches it.
type QuestionWaiterFor interface {
	WaitQuestionFor(ctx context.Context, sessionID string, prompts []string, tool string) ([]string, bool)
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
	if sameTwice(p.Questions) {
		// Claude's answer names a question by its text: two alike in one
		// form cannot be told apart, so the form is left to the terminal.
		return wire.QuestionResult{Reason: wire.AskTimeout}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(p.TimeoutSec)*time.Second)
	defer cancel()
	var choices []string
	if f, named := w.(QuestionWaiterFor); named {
		choices, ok = f.WaitQuestionFor(ctx, id, p.Questions, h.takeAsk(id, p.Questions, approval.Untied))
	} else {
		choices, ok = w.WaitQuestion(ctx, id, p.Questions)
	}
	if !ok || len(choices) != len(p.Questions) {
		return wire.QuestionResult{Reason: wire.AskTimeout}, nil
	}
	// Under Claude's own wording, one for one by position, and in order
	// for the hook that writes them so.
	answers := make(map[string]string, len(choices))
	for i, q := range p.Questions {
		answers[q] = choices[i]
	}
	return wire.QuestionResult{Answers: answers, Choices: choices, Reason: wire.AskAnswered}, nil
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
	at      time.Time
}

// maxAskNotes bounds the asks remembered per session, and askNoteLife how
// long one is: the question hook gives up after hookAskSeconds (540 s, in
// cmd/togo), so a note older than that names no hook that still waits.
const (
	maxAskNotes = 8
	askNoteLife = 540 * time.Second
)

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
	n := askNote{tool: p.ToolUseID, at: h.now()}
	for _, q := range p.ToolInput.Questions {
		n.prompts = append(n.prompts, q.Question)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.named == nil {
		h.named = map[string]bool{}
	}
	h.named[id] = true
	notes := append(h.liveAsksLocked(id), n)
	if over := len(notes) - maxAskNotes; over > 0 {
		// A note pushed out for room still stands for a dialog that may
		// wait: no ask of the session is named until it would have ended.
		if h.untiedUntil == nil {
			h.untiedUntil = map[string]time.Time{}
		}
		for _, gone := range notes[:over] {
			if until := gone.at.Add(askNoteLife); until.After(h.untiedUntil[id]) {
				h.untiedUntil[id] = until
			}
		}
		notes = notes[over:]
	}
	h.setAsksLocked(id, notes)
}

// takeAsk returns the id of the one ask with these prompts that the
// session's PreToolUse hook named, and forgets it. untied stands for no
// ask at all: when two or more notes fit, when a note with these prompts
// was pushed out for room or doubled before, until those notes would have
// ended, and when the session names its asks but named none like this.
// Only a session that never named an ask to this helper gets "": its hook
// is version 1's, without a name.
func (h *Handlers) takeAsk(id string, prompts []string, untied string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	notes := h.liveAsksLocked(id)
	// The notes hold the questions redacted, as the payload came: the
	// hook's are matched the same way, and kept no further.
	prompts = approval.RedactPrompts(prompts)
	key := promptsHash(prompts)
	if _, ok := h.untiedUntil[id]; ok {
		return untied
	}
	if _, ok := h.doubt[id][key]; ok {
		return untied
	}
	var fits []int
	for i, n := range notes {
		if slices.Equal(n.prompts, prompts) {
			fits = append(fits, i)
		}
	}
	switch {
	case len(fits) == 1:
		i := fits[0]
		tool := notes[i].tool
		h.setAsksLocked(id, append(notes[:i:i], notes[i+1:]...))
		return tool
	case len(fits) > 1:
		h.doubtLocked(id, key, notes[fits[len(fits)-1]].at.Add(askNoteLife))
		return untied
	case h.named[id]:
		return untied
	}
	return ""
}

// doubtLocked marks the questions hashed key of session id untied until
// then. Callers hold h.mu.
func (h *Handlers) doubtLocked(id string, key uint64, until time.Time) {
	if h.doubt == nil {
		h.doubt = map[string]map[uint64]time.Time{}
	}
	if h.doubt[id] == nil {
		h.doubt[id] = map[uint64]time.Time{}
	}
	if until.After(h.doubt[id][key]) {
		h.doubt[id][key] = until
	}
}

// promptsHash stands for a list of questions where comparing is enough.
func promptsHash(prompts []string) uint64 {
	f := fnv.New64a()
	for _, p := range prompts {
		f.Write([]byte(p))
		f.Write([]byte{0})
	}
	return f.Sum64()
}

// askDone forgets the ask a call that ended named, or all of the session's
// when it ended.
func (h *Handlers) askDone(id string, payload json.RawMessage, ended bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ended {
		delete(h.asks, id)
		delete(h.doubt, id)
		delete(h.untiedUntil, id)
		delete(h.named, id)
		return
	}
	var p struct {
		ToolUseID string `json:"tool_use_id"`
	}
	if len(payload) == 0 || json.Unmarshal(payload, &p) != nil || p.ToolUseID == "" {
		return
	}
	h.setAsksLocked(id, slices.DeleteFunc(h.liveAsksLocked(id), func(n askNote) bool { return n.tool == p.ToolUseID }))
}

// liveAsksLocked is the session's notes still young enough to name a
// waiting hook. Callers hold h.mu.
func (h *Handlers) liveAsksLocked(id string) []askNote {
	now := h.now()
	// What ended goes whenever the notes are touched: doubts and the
	// untied time as much as the notes.
	for key, until := range h.doubt[id] {
		if !now.Before(until) {
			delete(h.doubt[id], key)
		}
	}
	if len(h.doubt[id]) == 0 {
		delete(h.doubt, id)
	}
	if until, ok := h.untiedUntil[id]; ok && !now.Before(until) {
		delete(h.untiedUntil, id)
	}
	notes := slices.DeleteFunc(h.asks[id], func(n askNote) bool { return now.Sub(n.at) >= askNoteLife })
	h.setAsksLocked(id, notes)
	return notes
}

// setAsksLocked keeps notes for the session, and no entry when none.
func (h *Handlers) setAsksLocked(id string, notes []askNote) {
	if len(notes) == 0 {
		delete(h.asks, id)
		return
	}
	if h.asks == nil {
		h.asks = map[string][]askNote{}
	}
	h.asks[id] = notes
}

// sameTwice reports two questions with the same text.
func sameTwice(prompts []string) bool {
	seen := map[string]bool{}
	for _, p := range prompts {
		if seen[p] {
			return true
		}
		seen[p] = true
	}
	return false
}
