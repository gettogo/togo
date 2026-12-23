package rpc_test

import (
	"encoding/json"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	_ "github.com/gettogo/togo/helper/internal/harness/adapters/codex"
	"github.com/gettogo/togo/helper/internal/harness/source/rpc"
)

func TestCodexRejectsUnofferedDecisionBeforeWrite(t *testing.T) {
	for _, method := range []string{"item/commandExecution/requestApproval", "item/fileChange/requestApproval"} {
		for _, tc := range []struct{ list, wrong, retry string }{
			{`["accept",{"acceptWithExecpolicyAmendment":{"execpolicy_amendment":["make"]}},"decline"]`, "acceptForSession", "accept"},
			{`["accept","cancel"]`, "decline", "cancel"},
			{`["accept","decline"]`, "cancel", "decline"},
			{`["acceptForSession","decline"]`, "accept", "decline"},
		} {
			t.Run(method+"/"+tc.wrong, func(t *testing.T) {
				env := harness.Env{Endpoint: "test"}
				request := rpc.Message{ID: json.RawMessage("7"), Method: method, Params: json.RawMessage(`{"availableDecisions":` + tc.list + `}`)}
				r, writes := rpc.PendingApprovalForTest(env.Endpoint, request)
				answer := func(id string) error {
					return r.Answer(t.Context(), env, "rq-7", map[string]json.RawMessage{"answers": json.RawMessage(`{"decision":["` + id + `"]}`)})
				}
				if err := answer(tc.wrong); err == nil || writes() != 0 {
					t.Fatalf("unoffered decision: err %v, writes %d", err, writes())
				}
				if err := answer(tc.retry); err != nil || writes() != 1 {
					t.Fatalf("same pending request: err %v, writes %d", err, writes())
				}
			})
		}
	}
}
