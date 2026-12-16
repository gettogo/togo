package codex

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

// Changing effort restarts the endpoint with codex resume. The thread
// survives even if its first record has not arrived when Send gets a turn.
func TestSendDuringCodexEffortChange(t *testing.T) {
	t.Parallel()
	const text = "Sent while changing effort"
	done := make(chan error, 1)
	var c *codexSession
	c = codexStart(t, 93, func(o *enginetest.Options) {
		o.BeforeRelaunch = func() {
			go func() { _, err := c.r.Send(text, harness.SendNow); done <- err }()
			select {
			case err := <-done:
				t.Errorf("send returned while relaunch held the writer: %v", err)
				done <- err
			case <-time.After(300 * time.Millisecond):
			}
		}
	}, sessiongen.Turn{Say: 20})
	support.SettleUntil(c.r, 1)
	c.joined(t)
	thread := c.compactThread(t)
	c.r.SetHubStatus("idle")
	if res, err := c.r.Act("set_effort", "", map[string]any{"id": "high"}); err != nil || res.Result != harness.ResultRelaunched {
		t.Fatalf("set_effort: %+v %v", res, err)
	}
	if rel := c.r.Relaunches(); len(rel) != 1 || len(rel[0]) < 3 || rel[0][1] != "resume" || rel[0][2] != thread {
		t.Fatalf("did not resume original thread: %q", rel)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(support.Quick):
		t.Fatal("send did not return")
	}
	if sent := c.r.Term.Submitted(); len(sent) != 1 || sent[0] != text {
		t.Fatalf("submitted %q", sent)
	}
}
