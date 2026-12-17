package dispatch

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// Text queued by an earlier helper, which named the agent's process by its
// start alone, is still this process's queue once the helper names it by
// its birth: the owner it was queued under is the one found.
func TestQueuedTextKeepsItsOwnerOverAnUpdate(t *testing.T) {
	at := time.Unix(1_700_000_000, 123_000_000)
	before := Binding{terminal.Binding{SessionID: "s1", ConversationID: "c1", Generation: "g1", Native: "n",
		Incarnation: terminal.Incarnation{PID: 42, Started: at}}}
	after := before
	after.Incarnation.Birth = "boot:4321"
	for _, named := range []bool{true, false} {
		if a, b := before.owner("tok", named), after.owner("tok", named); a != b {
			t.Fatalf("named %v: queued under %s, looked for under %s", named, a, b)
		}
	}
}
