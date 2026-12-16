package approval

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/harness/redact"
	"github.com/gettogo/togo/helper/internal/wire"
)

// questionWait is a blocking AskUserQuestion hook holding Claude's question
// dialog until the phone answers: the hook replies with the answers as the
// tool's updatedInput, so nothing is typed into the pane.
type questionWait struct {
	session string
	prompts []string
	ch      chan map[string]string
	// tool is the agent's own id of the ask the hook waits for, when the
	// hook said it; since is when the hook began to wait.
	tool  string
	since time.Time
	// asked is prompts as the agent's records carry them, redacted: what
	// an answer names its questions by.
	asked []string
}

// WaitQuestion blocks until AnswerQuestion delivers answers for these
// question prompts in this session, or ctx ends (the hook timed out or was
// killed because the question was answered at the desk). A newer wait for
// the same questions replaces an older one, whose call returns false.
func (s *Store) WaitQuestion(ctx context.Context, sessionID string, prompts []string) (map[string]string, bool) {
	return s.WaitQuestionFor(ctx, sessionID, prompts, "")
}

// WaitQuestionFor is WaitQuestion for the one ask tool, Claude's tool_use
// id of the question, when the hooks named it: only an answer to that very
// ask reaches it.
func (s *Store) WaitQuestionFor(ctx context.Context, sessionID string, prompts []string, tool string) (map[string]string, bool) {
	w := &questionWait{session: sessionID, prompts: slices.Clone(prompts), ch: make(chan map[string]string, 1),
		tool: tool, since: s.cfg.Clock(), asked: RedactPrompts(prompts)}
	s.mu.Lock()
	for id, old := range s.questions {
		if old.session == sessionID && slices.Equal(old.prompts, prompts) {
			close(old.ch)
			delete(s.questions, id)
		}
	}
	s.nextWait++
	id := s.nextWait
	s.questions[id] = w
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.questions[id] == w {
			delete(s.questions, id)
		}
		s.mu.Unlock()
	}()
	select {
	case a, ok := <-w.ch:
		return a, ok
	case <-ctx.Done():
		return nil, false
	}
}

// AnswerQuestion hands answers, keyed by question prompt, to the hook
// waiting on exactly these prompts in this session. It reports false when
// no hook waits for them, so the caller answers another way.
func (s *Store) AnswerQuestion(sessionID string, prompts []string, answers map[string]string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, w := range s.questions {
		if w.session == sessionID && slices.Equal(w.prompts, prompts) {
			w.ch <- answers
			delete(s.questions, id)
			return true
		}
	}
	return false
}

// AnswerQuestionTaken is AnswerQuestion that also reports whether the hook
// took the answers: the acknowledgement of this very answer. A hook that
// timed out as the answers came was waiting but did not take them.
func (s *Store) AnswerQuestionTaken(sessionID string, prompts []string, answers map[string]string) (waiting, taken bool) {
	s.mu.Lock()
	var w *questionWait
	for id, q := range s.questions {
		if q.session == sessionID && slices.Equal(q.prompts, prompts) {
			w = q
			w.ch <- answers
			delete(s.questions, id)
			break
		}
	}
	s.mu.Unlock()
	if w == nil {
		return false, false
	}
	return true, drained(func() int { return len(w.ch) })
}

// QuestionWaiting reports whether a hook holds a question in the session.
func (s *Store) QuestionWaiting(sessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.questionWaitingLocked(sessionID)
}

func (s *Store) questionWaitingLocked(sessionID string) bool {
	for _, w := range s.questions {
		if w.session == sessionID {
			return true
		}
	}
	return false
}

// CloseScreenPrompts closes, as answered at the desk, the pending requests
// the watcher opened for a session's screen: the screen now shows a step
// of a dialog another request stands for (Claude's question dialog, whose
// question item the phone shows), so one opened for an earlier step would
// linger, not answerable.
func (s *Store) CloseScreenPrompts(_ context.Context, sessionID string) {
	mu := s.lockFor(sessionID)
	mu.Lock()
	defer mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeScreenLocked(sessionID)
}

func (s *Store) closeScreenLocked(sessionID string) {
	for cur := s.pendingForSession(sessionID); cur != nil && cur.a.Source == wire.SourceScreen; cur = s.pendingForSession(sessionID) {
		s.closeLocked(cur, wire.ResolutionDesk)
	}
}

// ClosePhone closes a pending approval as answered on the phone, for an
// answer that reached the agent another way than approval.answer: the
// keys of a question card, or a hook's reply.
func (s *Store) ClosePhone(requestID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[requestID]; ok && e.state == statePending {
		s.closeLocked(e, wire.ResolutionPhone)
	}
}

// screenRequestFor returns the id of the pending request the watcher
// opened for the prompt the session's screen shows now, or "". The key
// drivers take it before the first key, once they hold the pane: that
// request, and no other, is the one the phone's answer settles. A prompt
// the detector does not read (omp's form) has none.
func (s *Store) screenRequestFor(ctx context.Context, sessionID string) string {
	screen, err := s.cfg.Tmux.CapturePane(ctx, target(sessionID))
	if err != nil {
		return ""
	}
	p, ok := detect.Detect(screen)
	if !ok {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.entries {
		if e.state == statePending && e.a.Source == wire.SourceScreen && e.a.SessionID != nil &&
			*e.a.SessionID == sessionID && e.fingerprint == p.Fingerprint {
			return e.a.RequestID
		}
	}
	return ""
}

// Untied is the ask a question hook waits for when which ask it stands
// for cannot be told: two named alike, or a name pushed out for room. No
// answer reaches it.
const Untied = "\x00untied"

// AnswerQuestionFor hands answers to the hook waiting on the ask the
// person saw, question item target. A hook that names its ask takes the
// answer only if that is target; one waiting Untied never. A hook without a
// name, from a session that never named an ask to this helper, takes it
// only from version 1 and only as the one hook waiting on these prompts;
// the workspace never answers it. waiting reports that a hook took the
// answers into its hand, taken (for the workspace) that it read them, and
// other that a hook waits on these prompts that this answer may not reach.
func (s *Store) AnswerQuestionFor(sessionID, target string, prompts []string, answers map[string]string, workspace bool) (waiting, taken, other bool) {
	s.mu.Lock()
	var match []uint64
	pick := uint64(0)
	for id, q := range s.questions {
		// Like with like: the item's questions are redacted, as Claude's
		// record is; the hook's are as Claude asked them.
		if q.session != sessionID || !slices.Equal(q.asked, prompts) {
			continue
		}
		match = append(match, id)
		if q.tool != "" && q.tool == target {
			pick = id
		}
	}
	if pick == 0 && !workspace && len(match) == 1 && s.questions[match[0]].tool == "" {
		pick = match[0]
	}
	if pick == 0 {
		s.mu.Unlock()
		return false, false, len(match) > 0
	}
	w := s.questions[pick]
	// The hook hands Claude the answers under the questions as it asked
	// them, one for one.
	out := make(map[string]string, len(answers))
	for i, p := range prompts {
		out[w.prompts[i]] = answers[p]
	}
	w.ch <- out
	delete(s.questions, pick)
	s.mu.Unlock()
	if !workspace {
		return true, false, false
	}
	return true, drained(func() int { return len(w.ch) }), false
}

// RedactPrompts is prompts as an AskUserQuestion call's payload and the
// agent's record carry them once redacted: a token, a key or a password in
// an address rewritten the same way. Only for matching; nothing unredacted
// is kept with it.
func RedactPrompts(prompts []string) []string {
	qs := make([]map[string]string, len(prompts))
	for i, p := range prompts {
		qs[i] = map[string]string{"question": p}
	}
	raw, err := json.Marshal(map[string]any{"tool_input": map[string]any{"questions": qs}})
	if err != nil {
		return slices.Clone(prompts)
	}
	var out struct {
		ToolInput struct {
			Questions []struct {
				Question string `json:"question"`
			} `json:"questions"`
		} `json:"tool_input"`
	}
	if json.Unmarshal(redact.JSON(raw), &out) != nil || len(out.ToolInput.Questions) != len(prompts) {
		return slices.Clone(prompts)
	}
	red := make([]string, len(prompts))
	for i, q := range out.ToolInput.Questions {
		red[i] = q.Question
	}
	return red
}
