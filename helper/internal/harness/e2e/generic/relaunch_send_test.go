package generic

import (
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
)

// TestRelaunchSlowListen: an API agent (OpenCode 1.x, Kilo Code) is started
// again and listens on its new port some time after the helper learned it:
// the session's history read and event stream dialled at once and found
// nothing. A prompt sent as soon as the agent runs is taken by it, and the
// helper must see the agent's record of it (the stream restarts after the
// prompt was written), so the send is not reported as not taken, which would
// have the user send the prompt twice. The conversation's earlier messages
// are read once the agent is there, without waiting for another record.
func TestRelaunchSlowListen(t *testing.T) {
	for _, agent := range []string{"opencode", "kilo"} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			lv := start(t, agent, func(o *enginetest.Options) { o.LaunchDelay = 1700 * time.Millisecond })
			r := lv.r
			lv.idle()
			before := len(r.Read().Items)
			r.Exit()
			r.Relaunch()
			r.SetHubStatus("idle")
			const text = "After the slow relaunch"
			if _, err := r.Send(text, harness.SendNow); err != nil {
				t.Fatalf("send after the relaunch: %v", err)
			}
			eventually(t, 30*time.Second, "the agent to be given the prompt", func() bool { return reaches(r, text, time.Millisecond) })
			var st enginetest.State
			st = r.SettleUntil(30*time.Second, func(st enginetest.State) bool { return sentFromPhone(st, text) == 1 })
			if n := sentFromPhone(st, text); n != 1 {
				t.Errorf("the prompt is shown %d times as sent from the phone", n)
			}
			if n := countSubmitted(r, text); n != 1 {
				t.Errorf("the agent was given the prompt %d times", n)
			}
			for _, it := range st.Items {
				if it.Notice != nil && strings.HasPrefix(it.Notice.Text, "Earlier messages are not shown") {
					if latest, _ := item(st, it.ID); latest.Notice != nil && strings.HasPrefix(latest.Notice.Text, "Earlier messages are not shown") {
						t.Errorf("the conversation's earlier messages were not read: %q", latest.Notice.Text)
					}
				}
			}
			if len(st.Items) < before {
				t.Errorf("the chat holds %d items after the relaunch, %d before", len(st.Items), before)
			}
		})
	}
}

// sentFromPhone counts the newest copies of the phone's prompts with text
// that are shown as sent.
func sentFromPhone(st enginetest.State, text string) int {
	newest := map[string]harness.Item{}
	for _, it := range st.Items {
		if it.User != nil && it.User.Text == text && it.Seq >= newest[it.ID].Seq {
			newest[it.ID] = it
		}
	}
	n := 0
	for _, it := range newest {
		if !it.User.Queued && !it.User.Withdrawn {
			n++
		}
	}
	return n
}

func countSubmitted(r *enginetest.Rig, text string) int {
	n := 0
	for _, s := range r.Term.Submitted() {
		if s == text {
			n++
		}
	}
	return n
}
