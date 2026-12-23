package engine

import (
	"strings"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source/httpsrc"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// formAdapterLocked identifies the built-in answer route for this ask.
// The session lock is held. Only inspect local state here, never try a
// delivery or probe a server. The handoff checks the route again.
func (s *sess) formAdapterLocked(it harness.Item) string {
	q := it.Question
	if s.ad == nil || s.ad.origin != "built-in" || !s.gateOK || s.degraded[harness.CapNeedsQuestions] ||
		it.Kind != harness.KindQuestion || it.ID == "" || q == nil || len(q.Questions) == 0 ||
		len(q.Answered) != 0 || q.Answerable != nil && !*q.Answerable || q.Approve != "" || q.Deny != "" {
		return ""
	}
	for _, field := range q.Questions {
		if field.Secret {
			return ""
		}
	}
	act := s.ad.Actions[harness.ActionAnswer]
	switch id := s.ad.Adapter.Adapter; id {
	case "claude":
		if len(act.Branch) == 0 && act.Builtin == "claude_ask" && takesText(q) {
			return id
		}
	case "omp", "copilot", "vibe":
		if len(act.Branch) == 0 && act.Builtin == "screen_answer" {
			return id
		}
	case "kimi":
		// Its approvals, told by their id, go another way.
		if n := len(act.Branch); n > 0 && act.Branch[n-1].When == "" && act.Branch[n-1].Builtin == "screen_answer" && !strings.HasPrefix(it.ID, "approval_") {
			return id
		}
	case "codex":
		if len(act.Branch) == 0 && act.Builtin == "rpc_reply" && s.env.Endpoint != "" {
			return id
		}
	case "opencode", "opencode2", "kilo":
		if _, err := httpsrc.Base(s.env); err != nil {
			return ""
		}
		path := "/question/"
		if id == "opencode2" {
			request, owner, _ := strings.Cut(it.ID, "~")
			if request == "" || owner == "" || strings.Contains(owner, "~") {
				return ""
			}
			path = "/form/"
		}
		// Both versions, and Kilo Code, branch on the target alone. A permission
		// selects another POST which cannot receive a form reply.
		for _, branch := range act.Branch {
			if branch.When != "" {
				cond, err := Render(branch.When, map[string]any{"target": it.ID})
				if err != nil {
					return ""
				}
				if !Truthy(cond) {
					continue
				}
			}
			if post := branch.HTTP; post != nil && post.Method == "POST" && strings.Contains(post.Path, path) {
				return id
			}
			break
		}
	}
	return ""
}

// liveFormAdapter checks a candidate against the waiting hook or runner.
// Call only with a snapshot, after releasing the session lock. A hook can
// publish back to the engine while the approval store is locked.
func (e *Engine) liveFormAdapter(session, endpoint, adapter string, it harness.Item) string {
	switch adapter {
	case "claude":
		h, ok := e.cfg.Approvals.(interface {
			questionHookFor
			QuestionWaitingFor(sessionID, target string, prompts []string) bool
		})
		if ok {
			prompts := make([]string, len(it.Question.Questions))
			for i, field := range it.Question.Questions {
				prompts[i] = field.Prompt
			}
			if h.QuestionWaitingFor(session, it.ID, prompts) {
				return adapter
			}
		}
	case "omp", "copilot", "kimi", "vibe":
		// Keys: the screen is read when they are typed, before each one.
		if _, ok := e.cfg.Approvals.(openChoiceKeyer); ok {
			return adapter
		}
	case "codex":
		runner, _ := harness.LookupRunner(spec.KindRPC)
		r, ok := runner.(interface {
			rpcAnswerer
			QuestionPending(endpoint, target, occurrence string) bool
		})
		if ok && r.QuestionPending(endpoint, it.ID, it.Question.Occurrence) {
			return adapter
		}
	case "opencode", "opencode2", "kilo":
		if _, ok := harness.LookupRunner(spec.KindHTTP); ok {
			return adapter
		}
	}
	return ""
}
