package engine

import (
	"encoding/json"
	"testing"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
)

// The chat's answer reaches an agent by a hook, a call or keys. Whichever
// it is, a permission that is not shown whole takes its deny alone.
func TestTheChatsAnswerToAnUnseenRequestIsOnlyADeny(t *testing.T) {
	targets := map[string]*wire.Inspection{
		"missing": inspection.Missing(),
		"cut":     {Kind: wire.SubjectCommand, Text: "make", Source: wire.SourceHook, OmittedBytes: 1},
	}
	whole := map[string]*wire.Inspection{
		"no inspection": nil,
		"whole":         {Kind: wire.SubjectCommand, Text: "make", Source: wire.SourceHook},
		"preview":       {Kind: wire.SubjectCommand, Text: "make", Source: wire.SourceScreen},
	}
	forEachWay(t, "unseen", func(t *testing.T, r *memoryRig) {
		ask := func(t *testing.T, target string, i *wire.Inspection, answers string) harness.ActionResult {
			t.Helper()
			it := question(target, asked, false)
			it.Question.Inspection = i
			if i != nil {
				it.Question.Approve, it.Question.Deny = "y", "n"
			}
			r.publish(it)
			res, err := r.e.Act(t.Context(), harness.ActionRequest{Session: r.id, Action: harness.ActionAnswer, Target: target,
				Args: map[string]json.RawMessage{"answers": json.RawMessage(answers)}})
			if err != nil {
				t.Fatal(err)
			}
			return res
		}
		n := 0
		next := func() string { n++; return "frm_u" + string(rune('a'+n)) + "~ses_1" }
		for name, i := range targets {
			for _, answers := range []string{`{"a":["y"]}`, `{"a":["Yes"]}`, `{"a":["go ahead"]}`, `{"a":["n","y"]}`, `{"a":["n","go ahead"]}`, `{"a":[]}`, `{"b":["n"]}`, `{"a":["n"],"b":["y"]}`} {
				before := r.sent()
				if res := ask(t, next(), i, answers); res.Result != harness.ResultFailed || res.Message != inspection.NotWhole || r.sent() != before {
					t.Errorf("%s: %s: %+v, %d sent", name, answers, res, r.sent()-before)
				}
			}
			before := r.sent()
			if res := ask(t, next(), i, `{"a":["n"]}`); res.Result != harness.ResultApplied || r.sent() != before+1 {
				t.Errorf("%s: not denied: %+v", name, res)
			}
		}
		// A tool that runs no command misses none.
		it := question(next(), asked, false)
		it.Question.Approve, it.Question.Deny, it.Question.NotCommand = "y", "n", "Write"
		r.publish(it)
		before := r.sent()
		res, err := r.e.Act(t.Context(), harness.ActionRequest{Session: r.id, Action: harness.ActionAnswer, Target: it.ID,
			Args: map[string]json.RawMessage{"answers": json.RawMessage(`{"a":["y"]}`)}})
		if err != nil || res.Result != harness.ResultApplied || r.sent() != before+1 {
			t.Errorf("a tool without a command: %+v, %v", res, err)
		}
		for name, i := range whole {
			before := r.sent()
			if res := ask(t, next(), i, `{"a":["y"]}`); res.Result != harness.ResultApplied || r.sent() != before+1 {
				t.Errorf("%s: not answered as before: %+v", name, res)
			}
		}
	})
}

// An answer for an item that is not known goes nowhere: nobody was shown
// what it asks.
func TestAnAnswerToAnUnknownItemGoesNowhere(t *testing.T) {
	forEachWay(t, "unknown", func(t *testing.T, r *memoryRig) {
		r.target = "per_7~ses_1"
		if res := r.answer(t); res.Result != harness.ResultFailed || res.Reason != harness.ReasonClosed || r.sent() != 0 {
			t.Errorf("%+v, %d sent", res, r.sent())
		}
	})
}

// A question answered through the request on screen says why that request
// refused it.
func TestAScreenRequestsRefusalReachesTheChat(t *testing.T) {
	res := refusedByRequest(approval.ErrNotWhole)
	if res.Result != harness.ResultFailed || res.Message != inspection.NotWhole {
		t.Errorf("%+v", res)
	}
	if res = refusedByRequest(approval.ErrUnknown); res.Message == inspection.NotWhole {
		t.Errorf("%+v", res)
	}
}
