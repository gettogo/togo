package opencode

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// A permission's reply says what it decided; the newer server's does too,
// and neither changes the question as it was shown before.
func TestAPermissionsReplySaysWhatItDecided(t *testing.T) {
	for reply, want := range map[string]string{"once": harness.DecidedAllowed, "always": harness.DecidedAllowed,
		"reject": harness.DecidedDenied, "later": ""} {
		if got := decidedBy(reply); got != want {
			t.Errorf("%q decided %q, want %q", reply, got, want)
		}
		id := needID("per_1", "ses_1")
		shown := &harness.QuestionBody{Questions: []harness.Question{{ID: "0"}}, Approve: "once", Deny: "reject"}
		e := &Events2{open: map[string]harness.Item{id: {ID: id, Kind: harness.KindQuestion, Question: shown}}}
		items, _ := e.permissionReplied(ev2{RequestID: "per_1", SessionID: "ses_1", Reply: reply})
		if len(items) != 1 || items[0].Question.Decided != want || items[0].Question.Answered["0"][0] != reply {
			t.Errorf("%q closed as %+v", reply, items)
		}
		if shown.Decided != "" || shown.Answered != nil {
			t.Errorf("%q changed the question already shown", reply)
		}
	}
}
