package engine

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// A permission whose record does not show what it allows is not approved
// from the phone, whichever way the answer comes; an open copy of it is
// sent as answered in the terminal. Its deny is taken.
func TestAPermissionNotShownIsNotApproved(t *testing.T) {
	t.Parallel()
	const id = "s_perm09"
	ap := &askingApprovals{}
	e, s := questionEngine(t, id, ap)
	answering(s)
	calls := &actCalls{}
	e.act = calls.act
	s.mu.Lock()
	perm := permission("Allow edit", nil)
	perm.Question.Unshown = true
	s.publishLocked([]harness.Item{perm}, nil)
	s.mu.Unlock()
	it, _ := e.log.Get(id, "per_1~ses_1")
	if b, _ := json.Marshal(it); !strings.Contains(string(b), `"answerable":false`) {
		t.Fatalf("sent as %s", b)
	}
	waitFor(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.needs.asked["per_1~ses_1"] != ""
	})
	for _, answer := range []string{`{"0":["once"]}`, `{"0":["always"]}`, `{"0":["reject","once"]}`, `{"0":["reject"],"1":["once"]}`, `{}`} {
		res, err := e.answerLocked(t.Context(), s, harness.ActionRequest{Session: id, Action: harness.ActionAnswer, Target: "per_1~ses_1",
			Args: map[string]json.RawMessage{"answers": json.RawMessage(answer)}})
		if err != nil || res.Result != harness.ResultFallback {
			t.Errorf("%s: %+v, %v", answer, res, err)
		}
	}
	_, _, _, chans := ap.snapshot()
	chans[0] <- "Allow once"
	time.Sleep(100 * time.Millisecond)
	if got := calls.list(); len(got) != 0 {
		t.Fatalf("answered %+v", got)
	}
	// The rig's act answers nothing itself: what comes back is no refusal.
	res, err := e.answerLocked(t.Context(), s, harness.ActionRequest{Session: id, Action: harness.ActionAnswer, Target: "per_1~ses_1",
		Args: map[string]json.RawMessage{"answers": json.RawMessage(`{"0":["reject"]}`)}})
	if err == nil && res.Message == "Answer this question in the terminal" {
		t.Fatalf("the deny was refused: %+v", res)
	}
}
