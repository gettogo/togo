package hookfed

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/source"
)

// concurrent delivers 100 calls at a time. Hold back the reader for the
// entire first burst, as can happen while the agent's version is checked.
// Neither of these agents writes a transcript for Togo to fall back on.
func TestFirstHookBurstBeforeSubscription(t *testing.T) {
	for _, a := range []hookAgent{cursorAgent, ampAgent} {
		t.Run(a.name, func(t *testing.T) {
			e := support.NewEnv(t, time.Hour)
			l := write(t, e, a, mixed(a, 40))
			id := enginetest.NewID()
			t.Cleanup(func() { source.Hooks.Forget(id) })
			// The sender needs only the session id. No engine yet exists
			// to subscribe or drain a call behind the test's back.
			sender := &enginetest.Rig{T: t, ID: id}
			first := l.Hooks[:100]
			for _, call := range first {
				if len(call.Writes) != 0 {
					t.Fatal("the first burst needs a transcript reader")
				}
			}
			support.Deliver(t, sender, a.name, first...)
			r := e.RigWith(t, enginetest.Options{Agent: a.name, ID: id})
			drain(r)
			run(t, r, a, l.Hooks[len(first):])
			before := settled(r, lastPrompt(a, l.Hooks))
			want := expected(a, l.Hooks)
			verify(t, "first burst", a, before, want, 0)
			checkHook(t, "first burst", a, before, l, true)
			r.Restart()
			after := r.Read()
			verify(t, "after restart", a, after, want, 0)
			support.Fail(t, "restart", enginetest.Restarted(before, after), l)
		})
	}
}
