package generic

import (
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
)

// TestHistoryReadOnce: an API agent's conversation past is read once at a
// start and once after a helper restart, after the event stream connected,
// and the open chats are told to start over at most once for it.
func TestHistoryReadOnce(t *testing.T) {
	for _, agent := range []string{"opencode", "kilo"} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			lv := start(t, agent)
			r := lv.r
			lv.idle()
			api := r.API()
			quiet(r)
			if n := len(api.HistoryReads()); n != 1 {
				t.Errorf("the past was read %d times at the start, want 1", n)
			}
			if n := historyResets(r); n > 1 {
				t.Errorf("the chat was reset %d times for the past at the start, want at most 1", n)
			}
			reads, resets := len(api.HistoryReads()), historyResets(r)
			r.Restart()
			quiet(r)
			if n := len(api.HistoryReads()) - reads; n != 1 {
				t.Errorf("the past was read %d times after a helper restart, want 1", n)
			}
			if n := historyResets(r) - resets; n > 1 {
				t.Errorf("the chat was reset %d times for the past after a restart, want at most 1", n)
			}
		})
	}
}

// TestHistoryStreamNeverOpens: after a helper restart the agent answers its
// messages route but its event stream does not begin. The chat still shows
// the conversation's past, read once; when the stream begins later, the
// past is read once more, as the first read may have missed what came
// before the stream.
func TestHistoryStreamNeverOpens(t *testing.T) {
	for _, agent := range []string{"opencode", "kilo"} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			lv := start(t, agent)
			r := lv.r
			lv.idle()
			api := r.API()
			quiet(r)
			reads := len(api.HistoryReads())
			api.HoldStreams()
			r.Restart()
			st := r.SettleUntil(30*time.Second, func(st enginetest.State) bool { return prompts(st) > 0 })
			if prompts(st) == 0 {
				t.Fatal("the chat shows no past while the stream does not begin")
			}
			if api.StreamsWaiting() == 0 {
				t.Fatal("the stream began: the test did not hold it")
			}
			if n := len(api.HistoryReads()) - reads; n != 1 {
				t.Errorf("the past was read %d times while the stream waits, want 1", n)
			}
			api.ReleaseStreams()
			eventually(t, 30*time.Second, "the past to be read after the stream began", func() bool {
				return len(api.HistoryReads())-reads >= 2
			})
			quiet(r)
			if n := len(api.HistoryReads()) - reads; n != 2 {
				t.Errorf("the past was read %d times in all, want 2", n)
			}
		})
	}
}

// quiet waits for the chat to settle, then past the engine's wait for a
// stream (historyHold, scaled), so a read it would still make is counted.
func quiet(r *enginetest.Rig) {
	r.Settle(3 * time.Second)
	time.Sleep(500 * time.Millisecond)
	r.Settle(3 * time.Second)
}

func historyResets(r *enginetest.Rig) int {
	n := 0
	for _, l := range r.Logs() {
		if strings.Contains(l, "chat reset (history)") {
			n++
		}
	}
	return n
}

func prompts(st enginetest.State) int {
	n := 0
	for _, it := range st.Items {
		if it.Kind == harness.KindUser {
			n++
		}
	}
	return n
}
