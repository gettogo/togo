package engine

import (
	"testing"
	"time"
)

// A send left uncertain by an earlier helper is sent again after an
// update, at the same end of the same agent's record: both attempts carry
// one mark identity, so a late original and the retry are never taken for
// two different sends.
func TestARetryAfterAnUpdateKeepsTheMarkIdentity(t *testing.T) {
	at := time.Unix(1_700_000_000, 123_000_000)
	before := PromptProcess{PID: 42, Started: at, Native: "ses_1"}
	after := before
	after.Birth = "boot:4321"
	if a, b := before.identity(), after.identity(); a != b {
		t.Fatalf("the first attempt is %s, the retry %s", a, b)
	}
}
