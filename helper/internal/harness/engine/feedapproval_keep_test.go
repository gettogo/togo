package engine

import (
	"sync"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// keepingApprovals is askingApprovals that remembers the callback each
// offered ask registered, as the approvals store does.
type keepingApprovals struct {
	askingApprovals
	kmu   sync.Mutex
	keeps map[string]func() bool
}

func (k *keepingApprovals) KeepOpen(id string, still func() bool) {
	k.kmu.Lock()
	defer k.kmu.Unlock()
	if k.keeps == nil {
		k.keeps = map[string]func() bool{}
	}
	k.keeps[id] = still
}

func (k *keepingApprovals) keep(id string) func() bool {
	k.kmu.Lock()
	defer k.kmu.Unlock()
	return k.keeps[id]
}

// The ask offered for an open question is kept past its lifetime while
// the question is open, and not once it was answered anywhere, the agent
// exited, the conversation moved, or the session was removed.
func TestOfferedAskIsKeptOnlyWhileItsQuestionIsOpen(t *testing.T) {
	t.Parallel()
	ends := map[string]func(e *Engine, s *sess){
		"answered at the desk": func(_ *Engine, s *sess) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.publishLocked([]harness.Item{permission("Allow shell: npm test", map[string][]string{"0": {"once"}})}, nil)
		},
		"answered on the phone": func(_ *Engine, s *sess) {
			s.mu.Lock()
			p := s.phoneTargetLocked("per_1~ses_1")
			p.sent = map[string][]string{"0": {"once"}}
			s.phoneBeginsLocked("per_1~ses_1", p)
			s.mu.Unlock()
			s.phoneReturned("per_1~ses_1", p, harness.ActionResult{Result: harness.ResultApplied}, nil)
			s.mu.Lock()
			defer s.mu.Unlock()
			s.publishLocked([]harness.Item{permission("Allow shell: npm test", map[string][]string{"0": {"once"}})}, nil)
		},
		"the agent exited": func(_ *Engine, s *sess) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.unansweredLocked()
			s.forgetQuestionsLocked()
		},
		"the conversation moved": func(_ *Engine, s *sess) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.startOverLocked("")
		},
		"the session was removed": func(_ *Engine, s *sess) { s.cancel() },
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			ap := &keepingApprovals{}
			e, s := questionEngine(t, "s_keep01", ap)
			answering(s)
			s.mu.Lock()
			s.publishLocked([]harness.Item{permission("Allow shell: npm test", nil)}, nil)
			s.mu.Unlock()
			waitFor(t, func() bool { _, ids, _, _ := ap.snapshot(); return len(ids) == 1 && ap.keep(ids[0]) != nil })
			_, ids, _, _ := ap.snapshot()
			still := ap.keep(ids[0])
			if !still() {
				t.Fatal("an open question's ask is not kept")
			}
			end(e, s)
			if still() {
				t.Fatalf("the ask is still kept after: %s", name)
			}
		})
	}
}
