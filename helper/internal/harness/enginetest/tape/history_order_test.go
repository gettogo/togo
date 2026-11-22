package tape

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
)

// When the helper starts following OpenCode 1.x or Kilo Code, it reads the
// conversation's past as soon as the stream names it. long-chat-restart
// must let that read finish before the agent writes its next turns:
// otherwise the past holds those turns or not depending on which came
// first, the stream's copies of them are mapped again or not, and two runs
// give two tapes (the first page's cursor 456 against 436). The read is
// held here until the scenario waits for it, or until the agent writes
// on, which is the latest real scheduling can answer it.
func TestLongChatRestartReadsThePastBeforeTheAgentWritesOn(t *testing.T) {
	support.Heavy(t)
	holdHistory = true
	t.Cleanup(func() { holdHistory = false })
	for _, agent := range []string{"opencode", "kilo"} {
		t.Run(agent, func(t *testing.T) {
			w, err := longChatRestart(t, agent)
			if sk, ok := err.(Skip); ok {
				t.Skip(string(sk))
			}
			if err != nil {
				t.Fatal(err)
			}
			reads := w.Rig.API().HistoryReads()
			if len(reads) == 0 {
				t.Fatal("the helper never read the conversation's past")
			}
			// The past the helper read is what the agent had written when the
			// helper started, no more.
			if r, from := reads[0], w.Rig.API().HeldFrom(); r.Answered != from {
				t.Errorf("the past was read from %d bytes of the agent's journal (asked at %d), %d when the helper started: the scenario wrote on before the helper had the past", r.Answered, r.Asked, from)
			}
		})
	}
}
