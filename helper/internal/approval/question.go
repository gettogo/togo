package approval

import (
	"context"
	"slices"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// questionWait is a blocking AskUserQuestion hook holding Claude's question
// dialog until the phone answers: the hook replies with the answers as the
// tool's updatedInput, so nothing is typed into the pane.
type questionWait struct {
	session string
	prompts []string
	ch      chan map[string]string
}

// WaitQuestion blocks until AnswerQuestion delivers answers for these
// question prompts in this session, or ctx ends (the hook timed out or was
// killed because the question was answered at the desk). A newer wait for
// the same questions replaces an older one, whose call returns false.
func (s *Store) WaitQuestion(ctx context.Context, sessionID string, prompts []string) (map[string]string, bool) {
	w := &questionWait{session: sessionID, prompts: slices.Clone(prompts), ch: make(chan map[string]string, 1)}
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
