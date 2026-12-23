package dispatch

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// An allow a client sends anyway reaches no agent when the request was not
// shown whole. The deny does.
func TestAnAllowForWhatWasNotShownReachesNoAgent(t *testing.T) {
	for name, tc := range map[string]struct {
		i     wire.Inspection
		whole bool
	}{
		"missing":         {wire.Inspection{Kind: wire.SubjectText, Text: "No request text supplied", Source: wire.SourceMissing}, false},
		"cut by one byte": {wire.Inspection{Kind: wire.SubjectCommand, Text: "cat list", Source: wire.SourceHook, OmittedBytes: 1}, false},
		"only a marker":   {wire.Inspection{Kind: wire.SubjectCommand, Text: "[redacted]", Source: wire.SourceHook, Redacted: true}, false},
		"partly hidden":   {wire.Inspection{Kind: wire.SubjectCommand, Text: "TOKEN=[redacted] ./deploy", Source: wire.SourceHook, Redacted: true}, true},
	} {
		for _, choice := range []string{"once", "reject"} {
			t.Run(name+"/"+choice, func(t *testing.T) {
				r := newAnswerRig(t, "live")
				action := terminal.QuestionAction(&tc.i, "/home/shop")
				choices := action.Offered([]workspace.Choice{{ID: "once", Label: "Allow once", Role: workspace.RoleAllow}, {ID: "reject", Label: "Deny", Role: workspace.RoleDeny}})
				if err := r.db.RecordReading(t.Context(), store.Reading{ConversationID: "chat", Requests: []store.RequestUpdate{{RunNative: "u1", Native: "q1",
					Question: "Run the tests?", ResponseMode: "live", State: "open", Action: action, Choices: choices}}}); err != nil {
					t.Fatal(err)
				}
				r.agent.mu.Lock()
				r.agent.q.Inspection, r.agent.q.AllowText = &tc.i, false
				r.agent.q.Options = []harness.Choice{{ID: "once", Label: "Allow once"}, {ID: "reject", Label: "Deny"}}
				r.agent.mu.Unlock()
				r.request = r.find(t, "q1")
				got := r.answer(t, "k1", choice)
				want := 0
				if tc.whole || choice == "reject" {
					want = 1
				}
				if r.agent.sent() != want || (got.State == "refused") != (want == 0) {
					t.Fatalf("%s %q, %d calls", got.State, got.Reason, r.agent.sent())
				}
			})
		}
	}
}
