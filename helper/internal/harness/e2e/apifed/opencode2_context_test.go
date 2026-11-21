package apifed

import (
	"math"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/coverage"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

// TestOpenCode2ContextPercent: a 2.x step ends with its tokens
// (session.step.ended, recorded on 2.2.5) and the model's window is in the
// model list (/api/model, limit.context: the rig serves the recorded list
// with the windows of adapters/opencode/testdata/v2/models-limits.json).
// After a step that used 100,000 tokens of big-pickle's 200,000 the status
// block says the context is 50 % full, and still does after a helper
// restart, when the conversation's past is read again
// (adapters/opencode/context2.go).
func TestOpenCode2ContextPercent(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "opencode2/capability/status.context")
	s := oc2Start(t, 74, nil, sessiongen.Turn{Say: 20, Tools: 1}, sessiongen.Turn{Say: 20})
	support.SettleUntil(s.r, 2)
	now := time.Now().UnixMilli()
	sess, msg := s.p.Session(), "msg_zz0001"
	event := func(id, typ string, data map[string]any) map[string]any {
		data["sessionID"] = sess
		return map[string]any{"id": "evt_" + id, "created": now, "type": typ, "data": data}
	}
	s.do(t, func() error {
		s.api.Append(
			event("ctx1", "session.step.started", map[string]any{"agent": "build", "assistantMessageID": msg,
				"model": map[string]any{"id": "big-pickle", "providerID": "opencode"}}),
			event("ctx2", "session.step.ended", map[string]any{"assistantMessageID": msg, "finish": "stop",
				"tokens": map[string]any{"input": 99000, "output": 1000, "reasoning": 0, "cache": map[string]any{"read": 0, "write": 0}}}),
		)
		return nil
	})
	has50 := func(st enginetest.State) bool {
		p := support.StatusOf(st).ContextPercent
		return p != nil && math.Abs(*p-50) < 0.05
	}
	// The window is read off the session's lock, after the step.
	support.WaitFor(t, s.r, "the context at 50 percent", has50)
	s.r.Restart()
	support.WaitFor(t, s.r, "the context at 50 percent after the restart", has50)
}
