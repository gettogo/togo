package engine

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

const nextList = "╭─ Next ───────────╮\n│ ❯ three          │\n│   four           │\n│ ⏎ select  ⎋ back │\n╰──────────────────╯"

type phoneKey struct{}

// A call that waits after its Enter finds the screen taken up by another
// phone when it reads on: its own phone went, or let the menu go, and the
// other phone attached to what the screen shows. The call hands back
// "not shown" and leaves the other phone's menu as it is, after a prompt
// and after a list choice alike. No key goes out for it.
func TestAMenuTakenUpMeanwhileIsNotReplaced(t *testing.T) {
	for _, after := range []string{"a prompt", "a list choice"} {
		for _, how := range []string{"the phone went", "the menu was let go"} {
			t.Run(after+", "+how, func(t *testing.T) {
				b := loadFieldBox(t, "omp-move-prompt-cursor.ansi")
				r := newFieldRig(t, func(typed, enters int) []string {
					switch {
					case after == "a prompt" && enters == 0 && typed == 0:
						return []string{b.draw("")}
					case after == "a prompt" && enters == 0:
						return []string{b.draw("abc")}
					case enters == 0:
						return []string{afterList}
					}
					return []string{nextList}
				})
				var gone atomic.Bool
				r.e.cfg.Client = func(ctx context.Context) any { return ctx.Value(phoneKey{}) }
				r.e.cfg.ClientClosed = func(owner any) bool { return gone.Load() && owner == "A" }
				r.e.cfg.ClientGone = func(ctx context.Context) bool { return r.e.cfg.ClientClosed(r.e.cfg.Client(ctx)) }
				a := context.WithValue(t.Context(), phoneKey{}, "A")
				bPhone := context.WithValue(t.Context(), phoneKey{}, "B")
				attach := func(ctx context.Context) *harness.Screen {
					t.Helper()
					res, err := r.e.Act(ctx, harness.ActionRequest{Session: r.id, Action: "terminal.attach"})
					if err != nil || res.Screen == nil || res.Screen.Interaction == "" {
						t.Fatalf("attach: %v (%s)", err, res.Message)
					}
					return res.Screen
				}
				raw := func(v any) json.RawMessage { b, _ := json.Marshal(v); return b }
				first := attach(a)

				// The call stops at its first reading after Enter.
				type stall struct{}
				held, resume := make(chan struct{}), make(chan struct{})
				var stopped atomic.Bool
				read := r.e.cfg.StyledScreen
				r.e.cfg.StyledScreen = func(ctx context.Context, id string) (string, error) {
					screen, err := read(ctx, id)
					if _, enters := r.counts(); ctx.Value(stall{}) == true && enters > 0 && stopped.CompareAndSwap(false, true) {
						close(held)
						<-resume
					}
					return screen, err
				}
				req := harness.ActionRequest{Session: r.id, Args: map[string]json.RawMessage{"interaction": raw(first.Interaction)}}
				if after == "a prompt" {
					req.Action, req.Target = "terminal.input", promptField
					req.Args["value"] = raw("abc")
				} else {
					req.Action, req.Target = "terminal.select", first.Picker.Items[0].ID
				}
				done := make(chan harness.ActionResult, 1)
				go func() {
					res, _ := r.e.Act(context.WithValue(a, stall{}, true), req)
					done <- res
				}()
				select {
				case <-held:
				case <-time.After(4 * time.Second):
					close(resume)
					t.Fatal("the call did not reach its reading after Enter")
				}
				if how == "the phone went" {
					gone.Store(true)
				} else if res, err := r.e.Act(a, harness.ActionRequest{Session: r.id, Action: "terminal.release",
					Args: map[string]json.RawMessage{"interaction": raw(first.Interaction)}}); err != nil || res.Result != harness.ResultApplied {
					close(resume)
					t.Fatal("release failed")
				}
				other := attach(bPhone)
				close(resume)
				var res harness.ActionResult
				select {
				case res = <-done:
				case <-time.After(4 * time.Second):
					t.Fatal("the call did not finish")
				}
				if r.e.menuOf(bPhone, r.id, other.Interaction) == nil {
					t.Error("the other phone's menu was replaced")
				}
				if res.Screen != nil || res.Result == harness.ResultApplied {
					t.Errorf("the call handed back %q with a screen %v, want not shown", res.Result, res.Screen != nil)
				}
				if _, enters := r.counts(); enters != 1 {
					t.Errorf("Enter pressed %d times, want once", enters)
				}
			})
		}
	}
}
