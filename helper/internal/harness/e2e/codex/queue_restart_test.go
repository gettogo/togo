package codex

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

// A setting change waits for the current turn while it holds the
// writer. The next prompt belongs to the same resumed thread.
func TestQueueThroughEffortChange(t *testing.T) {
	t.Parallel()
	c := codexStart(t, 95, func(o *enginetest.Options) { o.Scale = 0.5 }, sessiongen.Turn{Say: 20})
	support.SettleUntil(c.r, 1)
	c.joined(t)
	thread := c.compactThread(t)
	release := c.hold(t, sessiongen.Turn{Say: 20}, method("turn/started"))
	defer release()
	c.r.SettleUntil(support.Quick, func(st enginetest.State) bool { return st.Mission.Summary.Working })
	const text = "Next on the same thread"
	sent, err := c.r.Send(text, harness.SendQueue)
	if err != nil || sent.Item.User == nil || !sent.Item.User.Queued {
		t.Fatalf("not queued: %v", err)
	}
	timer := time.AfterFunc(time.Second, release)
	defer timer.Stop()
	if res, err := c.r.Act("set_effort", "", map[string]any{"id": "high"}); err != nil || res.Result != harness.ResultRelaunched {
		t.Fatalf("set_effort: %+v %v", res, err)
	}
	if rel := c.r.Relaunches(); len(rel) != 1 || len(rel[0]) < 3 || rel[0][1] != "resume" || rel[0][2] != thread {
		t.Fatalf("relaunch %q", rel)
	}
	c.joined(t)
	c.r.SettleUntil(support.Quick, func(enginetest.State) bool { return len(c.r.Term.Submitted()) > 0 })
	if got := c.r.Term.Submitted(); len(got) != 1 || got[0] != text {
		t.Fatalf("submitted %q", got)
	}
}
