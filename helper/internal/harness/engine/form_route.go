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
		h, ok := s.e.cfg.Approvals.(interface {
			questionHookFor
			QuestionWaitingFor(sessionID, target string, prompts []string) bool
		})
		if ok && len(act.Branch) == 0 && act.Builtin == "claude_ask" && takesText(q) {
			prompts := make([]string, len(q.Questions))
			for i, field := range q.Questions {
				prompts[i] = field.Prompt
			}
			if h.QuestionWaitingFor(s.id, it.ID, prompts) {
				return id
			}
		}
	case "codex":
		runner, _ := harness.LookupRunner(spec.KindRPC)
		r, ok := runner.(interface {
			rpcAnswerer
			QuestionPending(endpoint, target, occurrence string) bool
		})
		if ok && len(act.Branch) == 0 && act.Builtin == "rpc_reply" &&
			s.env.Endpoint != "" && r.QuestionPending(s.env.Endpoint, it.ID, q.Occurrence) {
			return id
		}
	case "opencode", "opencode2":
		if _, ok := harness.LookupRunner(spec.KindHTTP); !ok {
			return ""
		}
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
		// Both versions branch on the target alone. A permission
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
