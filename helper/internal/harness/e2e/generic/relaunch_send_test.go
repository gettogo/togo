package generic

import (
	"net/http"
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
			// The stream feed dials about 0, 0.5, 1.5 and 3.5 s after the
			// port is published (httpsrc BackoffMin, doubling): listening at
			// 2.2 s falls between the third and the fourth, with room for a
			// loaded machine to be late either way.
			lv := start(t, agent, func(o *enginetest.Options) { o.LaunchDelay = 2200 * time.Millisecond })
			r := lv.r
			lv.idle()
			r.Exit()
			readsBefore := historyReads(r)
			r.Relaunch()
			r.SetHubStatus("idle")
			// The window was exercised: the helper dialled the port before
			// the agent listened and was refused.
			refused := false
			for _, l := range r.Logs() {
				refused = refused || strings.Contains(l, "connection refused")
			}
			if !refused {
				t.Fatal("no dial was refused before the agent listened: the test did not exercise the window")
			}
			const text = "After the slow relaunch"
			if _, err := r.Send(text, harness.SendNow); err != nil {
				t.Fatalf("send after the relaunch: %v", err)
			}
			eventually(t, 30*time.Second, "the agent to be given the prompt", func() bool { return reaches(r, text, time.Millisecond) })
			st := r.SettleUntil(30*time.Second, func(st enginetest.State) bool { return sentFromPhone(st, text) == 1 })
			if n := sentFromPhone(st, text); n != 1 {
				t.Errorf("the prompt is shown %d times as sent from the phone", n)
			}
			if n := countSubmitted(r, text); n != 1 {
				t.Errorf("the agent was given the prompt %d times", n)
			}
			// The conversation's past was asked of the agent once it
			// listened (calls reach only a listening server), and the chat
			// does not end up saying its earlier messages are not shown.
			if got := historyReads(r); got <= readsBefore {
				t.Errorf("the history route was asked %d times after the agent listened, want at least one", got-readsBefore)
			}
			for _, it := range st.Items {
				if it.Notice == nil || !strings.HasPrefix(it.ID, "history-partial-") {
					continue
				}
				if latest, _ := item(st, it.ID); latest.Notice != nil && strings.HasPrefix(latest.Notice.Text, "Earlier messages are not shown") {
					t.Errorf("the conversation's earlier messages were not read: %q", latest.Notice.Text)
				}
			}
		})
	}
}

// TestRelaunchStreamLate: an API agent (OpenCode 1.x, Kilo Code) is started
// again; the helper reads the conversation's past at once, but the event
// stream connects only after a prompt sent from the phone was taken and
// recorded (its first dial came before the agent listened, the next after
// a backoff). The stream starts at the moment it connects, so the record
// of the prompt is only in the past, which was read before it was written.
// The send must still be confirmed, once, and not reported as not taken.
func TestRelaunchStreamLate(t *testing.T) {
	for _, agent := range []string{"opencode", "kilo"} {
		t.Run(agent, func(t *testing.T) { relaunchStreamLate(t, agent, false) })
		// The server listens before its stream route works: the first dial
		// is answered with an error, which lets the past be read, and the
		// next one connects.
		t.Run(agent+" refuses first", func(t *testing.T) { relaunchStreamLate(t, agent, true) })
	}
}

func relaunchStreamLate(t *testing.T, agent string, refuse bool) {
	t.Parallel()
	lv := start(t, agent)
	r := lv.r
	lv.idle()
	r.Exit()
	api := r.API()
	reads := len(api.HistoryReads())
	recorded := make(chan struct{}, 1)
	take := r.Term.OnSubmit
	r.Term.OnSubmit = func(text string) {
		take(text)
		recorded <- struct{}{}
	}
	if refuse {
		api.RefuseStreams(http.StatusServiceUnavailable, 1)
	}
	api.HoldStreams()
	r.Relaunch()
	r.SetHubStatus("idle")
	eventually(t, 30*time.Second, "the past read while the stream waits", func() bool {
		return len(api.HistoryReads()) > reads && api.StreamsWaiting() > 0
	})
	const text = "After the late stream"
	sent := make(chan error, 1)
	go func() {
		_, err := r.Send(text, harness.SendNow)
		sent <- err
	}()
	select {
	case <-recorded:
	case <-time.After(30 * time.Second):
		t.Fatal("the agent was not given the prompt")
	}
	api.ReleaseStreams()
	select {
	case err := <-sent:
		if err != nil {
			t.Fatalf("send after the relaunch: %v", err)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("the send did not return")
	}
	st := r.SettleUntil(30*time.Second, func(st enginetest.State) bool { return sentFromPhone(st, text) == 1 })
	if n := sentFromPhone(st, text); n != 1 {
		t.Errorf("the prompt is shown %d times as sent from the phone", n)
	}
	if n := countSubmitted(r, text); n != 1 {
		t.Errorf("the agent was given the prompt %d times", n)
	}
}

// historyReads counts the reads of the conversation's messages the agent's
// server has answered.
func historyReads(r *enginetest.Rig) int {
	n := 0
	for _, c := range r.API().Calls() {
		if c.Method == "GET" && strings.Contains(c.Path, "/session/") && strings.Contains(c.Path, "/message") {
			n++
		}
	}
	return n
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
