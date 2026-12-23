package codex

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

func TestCodexApprovalChoices(t *testing.T) {
	defaults := []string{"accept", "acceptForSession", "decline"}
	for _, tc := range []struct {
		name, list string
		want       []string
	}{
		{"omitted", "", defaults},
		{"null", "null", defaults},
		{"empty", "[]", nil},
		{"amendment", `[{"acceptWithExecpolicyAmendment":{"execpolicy_amendment":["make"]}}]`, nil},
		{"unknown", `["newDecision"]`, nil},
		{"one", `["decline"]`, []string{"decline"}},
		{"cancel", `["accept","cancel"]`, []string{"accept", "cancel"}},
		{"both", `["cancel","accept","decline","cancel"]`, []string{"accept", "decline", "cancel"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params := `{"threadId":"t","turnId":"u","itemId":"x"`
			if tc.list != "" {
				params += `,"availableDecisions":` + tc.list
			}
			params += "}"
			m := NewAppServer(harness.Env{SessionID: "s"})
			items, _ := m.Map(harness.Record{Data: json.RawMessage(`{"id":7,"method":"item/commandExecution/requestApproval","params":` + params + `}`)})
			if len(items) != 1 || items[0].Question == nil {
				t.Fatalf("missing question: %+v", items)
			}
			body := items[0].Question
			q := body.Questions[0]
			var ids []string
			for _, o := range q.Options {
				ids = append(ids, o.ID)
			}
			if !slices.Equal(ids, tc.want) || (body.Approve == "accept") != slices.Contains(tc.want, "accept") || (body.Deny == "decline") != slices.Contains(tc.want, "decline") {
				t.Fatalf("got options %v approve %q deny %q", ids, body.Approve, body.Deny)
			}
			if len(ids) == 0 && (body.Answerable == nil || *body.Answerable || !strings.Contains(q.Prompt, "terminal")) {
				t.Fatal("missing terminal fallback and reason")
			}
			for _, d := range []string{"accept", "acceptForSession", "decline", "cancel"} {
				raw, err := answerApproval(json.RawMessage(params), map[string]json.RawMessage{"answers": json.RawMessage(`{"decision":["` + d + `"]}`)})
				if slices.Contains(ids, d) {
					if err != nil || string(raw) != `{"decision":"`+d+`"}` {
						t.Fatalf("%s: %s %v", d, raw, err)
					}
				} else if err == nil || raw != nil {
					t.Fatalf("unlisted decision %s returned %s", d, raw)
				}
			}
		})
	}
}
