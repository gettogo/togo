package tape

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
)

// When OpenCode 1.x or Kilo Code moves to a new conversation, the engine
// starts the chat over and reads the new conversation's past, holding the
// stream's records until it has it. new-conversation must open the chat
// again after that read: a log that is quiet only because the read is out
// gave a chat with the prompt and nothing else on one run and the whole
// turn on another. The read is held here for longer than a quiet log
// lasts, as on a busy machine.
func TestNewConversationOpensAfterItsPastIsRead(t *testing.T) {
	support.Heavy(t)
	for _, agent := range []string{"opencode", "kilo"} {
		t.Run(agent, func(t *testing.T) {
			released := make(chan struct{})
			beforeNewConversation = func(w *World) {
				s := w.Rig.API()
				s.HoldHistory()
				go func() {
					defer close(released)
					defer s.ReleaseHistory()
					deadline := time.Now().Add(20 * time.Second)
					for !s.HistoryWaiting() && time.Now().Before(deadline) {
						time.Sleep(10 * time.Millisecond)
					}
					// The read is out; keep it out a while.
					time.Sleep(2 * time.Second)
				}()
			}
			t.Cleanup(func() { beforeNewConversation = nil })
			w, err := newConversation(t, agent)
			if sk, ok := err.(Skip); ok {
				t.Skip(string(sk))
			}
			if err != nil {
				t.Fatal(err)
			}
			<-released
			res, ok := lastOpen(w.Rec.Lines())
			if !ok {
				t.Fatal("the tape has no open")
			}
			first, _ := firstOpen(w.Rec.Lines())
			if !enginetest.RepliedAfter(first.Epoch)(enginetest.State{Epoch: res.Epoch, Items: res.Items}) {
				t.Errorf("the chat was opened again before the new conversation's past was read: %d items in epoch %s", len(res.Items), res.Epoch)
			}
			// The first read is the past when the helper started; the second,
			// the new conversation's, which the open must come after.
			if n := len(w.Rig.API().HistoryReads()); n < 2 {
				t.Errorf("the helper read the past %d times, not the new conversation's", n)
			}
		})
	}
}

// opens are the results of the tape's harness.open calls, in order.
func opens(lines [][]byte) []harness.OpenResult {
	var ids []json.RawMessage
	var out []harness.OpenResult
	for _, l := range lines {
		var f struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
		}
		if json.Unmarshal(l, &f) != nil || f.ID == nil {
			continue
		}
		if f.Method == harness.MethodOpen {
			ids = append(ids, f.ID)
			continue
		}
		for _, id := range ids {
			if string(id) == string(f.ID) && f.Result != nil {
				var r harness.OpenResult
				if json.Unmarshal(f.Result, &r) == nil {
					out = append(out, r)
				}
			}
		}
	}
	return out
}

func firstOpen(lines [][]byte) (harness.OpenResult, bool) {
	o := opens(lines)
	if len(o) == 0 {
		return harness.OpenResult{}, false
	}
	return o[0], true
}

func lastOpen(lines [][]byte) (harness.OpenResult, bool) {
	o := opens(lines)
	if len(o) == 0 {
		return harness.OpenResult{}, false
	}
	return o[len(o)-1], true
}
