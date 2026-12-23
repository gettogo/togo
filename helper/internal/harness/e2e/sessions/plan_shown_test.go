package sessions

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Claude Code's transcript holds its plan whole, and the chat shows it: it
// is approved there, though not from the request read off the screen, which
// has the question alone. A plan that carries more than its text is not.
func TestAPlanShownWholeIsApprovedInTheChat(t *testing.T) {
	for _, whole := range []bool{true, false} {
		env := support.NewEnv(t, 10*time.Minute)
		l, err := sessiongen.Write(env.Home, &sessiongen.Claude{}, sessiongen.Script{Seed: 41, Start: env.Start, Cwd: env.Cwd, Turns: []sessiongen.Turn{{Say: 20}}})
		if err != nil {
			t.Fatal(err)
		}
		input := map[string]any{"plan": "1. Add a retry wrapper\n2. Test it"}
		if !whole {
			input["allowedPrompts"] = []string{"run anything"}
		}
		line, _ := json.Marshal(map[string]any{"type": "assistant", "uuid": "a3", "timestamp": time.Now().UTC().Format(time.RFC3339), "isSidechain": false,
			"message": map[string]any{"id": "m3", "role": "assistant", "model": "claude-opus-5-5", "content": []any{
				map[string]any{"type": "tool_use", "id": "toolu_9", "name": "ExitPlanMode", "input": input}}}})
		f, err := os.OpenFile(l.Mains[0], os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(append(line, '\n')); err != nil {
			t.Fatal(err)
		}
		f.Close()
		r := env.Rig(t, "claude")
		open := func(st enginetest.State) bool {
			return len(support.Items(st, func(it harness.Item) bool { return it.ID == "toolu_9" && it.Kind == harness.KindQuestion })) == 1
		}
		if !open(r.SettleUntil(support.Quick, open)) {
			t.Fatal("the plan is not in the chat")
		}
		r.Term.Open(&enginetest.Dialog{Screen: r.Term.MustCapture("detect/testdata/claude/plan-approval.txt")})
		r.Look()
		var request string
		for _, a := range r.WaitPending(1, support.Quick) {
			if a.Source != wire.SourceAsk {
				request = a.RequestID
			}
		}
		for _, d := range []string{"approve", "option:1", "option:2"} {
			if err := r.Answer(request, d); err == nil || len(r.Term.KeysSent()) != 0 {
				t.Fatalf("%s to the request: %v, keys %q", d, err, r.Term.KeysSent())
			}
		}
		res, err := r.Act("answer", "toolu_9", map[string]any{"answers": map[string][]string{"plan": {"manual"}}})
		if keys := r.Term.KeysSent(); whole != (len(keys) > 0) || whole != (err == nil && res.Result == harness.ResultApplied) {
			t.Fatalf("whole %v: %+v, %v, keys %q", whole, res, err, keys)
		}
	}
}
