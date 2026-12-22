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
	ch      chan []string
	done    <-chan struct{}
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
func (s *Store) WaitQuestion(ctx context.Context, sessionID string, prompts []string) ([]string, bool) {
	return s.WaitQuestionFor(ctx, sessionID, prompts, "")
}

// WaitQuestionFor is WaitQuestion for the one ask tool, Claude's tool_use
// id of the question, when the hooks named it: only an answer to that very
// ask reaches it.
func (s *Store) WaitQuestionFor(ctx context.Context, sessionID string, prompts []string, tool string) ([]string, bool) {
	w := &questionWait{session: sessionID, prompts: slices.Clone(prompts), ch: make(chan []string, 1),
		tool: tool, since: s.cfg.Clock(), asked: RedactPrompts(prompts), done: ctx.Done()}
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
	if alike(prompts) {
		return false
	}
	choices := make([]string, len(prompts))
	for i, p := range prompts {
		choices[i] = answers[p]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, w := range s.questions {
		if w.session == sessionID && slices.Equal(w.prompts, prompts) {
			w.ch <- choices
			delete(s.questions, id)
			return true
		}
	}
	return false
}

// alike reports two questions of one form with the same text: Claude's
// answer format names an answer by the question's text, so it cannot tell
// them apart.
func alike(prompts []string) bool {
	seen := map[string]bool{}
	for _, p := range prompts {
		if seen[p] {
			return true
		}
		seen[p] = true
	}
	return false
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

// CloseGone closes a pending approval nobody answered: withdrawn because
// another request stands for its prompt, or its question went away.
func (s *Store) CloseGone(requestID, replacedBy string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[requestID]; ok && e.state == statePending {
		event := wire.ApprovalClosedEvent{Resolution: wire.ResolutionGone}
		// Only the engine's own ask can yield to a real dialog. The dialog
		// already sent its own alert, so clear the ask's alert as usual.
		if replacedBy != "" && e.a.Source == wire.SourceAsk && e.a.OfferID != "" && e.a.SessionID != nil {
			// A richer inspection may already have retired the dialog ID
			// while the engine was waiting for its ask to finish opening.
			if next := s.pendingForSession(*e.a.SessionID); next != nil &&
				(next.a.RequestID == replacedBy || slices.Contains(next.retired, replacedBy)) {
				event.ReplacedBy = next.a.RequestID
			}
		}
		s.closeEventLocked(e, event)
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

// QuestionWaitingFor checks the workspace route without consuming the hook.
// Its eventual handoff repeats this check under the same lock.
func (s *Store) QuestionWaitingFor(sessionID, target string, prompts []string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	pick, _ := s.questionMatchLocked(sessionID, target, prompts, true)
	return pick != 0
}

// Compare the displayed wording with the redacted ask, but check uniqueness
// against the actual prompts Claude will use as keys in the answer.
func (s *Store) questionMatchLocked(sessionID, target string, prompts []string, workspace bool) (uint64, bool) {
	var pick, last uint64
	matches := 0
	for id, q := range s.questions {
		if q.session != sessionID || !slices.Equal(q.asked, prompts) {
			continue
		}
		last = id
		matches++
		if q.tool != "" && q.tool != Untied && q.tool == target {
			if pick != 0 {
				return 0, true
			}
			pick = id
		}
	}
	if pick == 0 && !workspace && matches == 1 && s.questions[last].tool == "" {
		pick = last
	}
	if pick != 0 {
		select {
		case <-s.questions[pick].done:
			return 0, true
		default:
		}
		if alike(s.questions[pick].prompts) {
			return 0, true
		}
	}
	return pick, matches > 0
}

// AnswerQuestionFor hands choices, one per question in their order, to
// the hook waiting on the ask the
// person saw, question item target. A hook that names its ask takes the
// answer only if that is target; one waiting Untied never. A hook without a
// name, from a session that never named an ask to this helper, takes it
// only from version 1 and only as the one hook waiting on these prompts;
// the workspace never answers it. waiting reports that a hook took the
// answers into its hand, taken (for the workspace) that it read them, and
// other that a hook waits on these prompts that this answer may not reach.
func (s *Store) AnswerQuestionFor(sessionID, target string, prompts, choices []string, workspace bool) (waiting, taken, other bool) {
	if len(choices) != len(prompts) {
		return false, false, false
	}
	s.mu.Lock()
	pick, matched := s.questionMatchLocked(sessionID, target, prompts, workspace)
	if pick == 0 {
		s.mu.Unlock()
		return false, false, matched
	}
	w := s.questions[pick]
	// In the order of the questions, never by their text: the hook puts
	// them under Claude's own wording, one for one.
	w.ch <- slices.Clone(choices)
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
