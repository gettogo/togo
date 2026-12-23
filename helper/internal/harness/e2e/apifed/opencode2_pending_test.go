package apifed

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

// The stream does not repeat a question asked before the helper started.
// Leave the same words open on two servers, then change one of the two
// requests while the helper is away. Only the new phone requests can answer.
func TestOpenCode2PendingAfterRestart(t *testing.T) {
	t.Parallel()
	start := func(seed int64) *oc2 {
		s := oc2Start(t, seed, nil, sessiongen.Turn{Say: 10})
		support.SettleUntil(s.r, 1)
		return s
	}
	ask := func(s *oc2) (id string) {
		s.do(t, func() (err error) { id, err = s.p.Ask(s.l, sessiongen.AskQuestion); return err })
		return id
	}
	request := func(s *oc2, id string) string {
		t.Helper()
		st := support.WaitFor(t, s.r, "the pending question", func(st enginetest.State) bool {
			return question(st, id).Question != nil
		})
		if question(st, id).ID != id+"~"+s.p.Session() || st.Mission.Summary.NeedsYou != 1 {
			t.Fatal("expected just this session's question")
		}
		return s.r.WaitPending(1, 5*time.Second)[0].RequestID
	}
	a, b := start(172), start(173)
	first, same := ask(a), ask(b)
	oldA, oldB := request(a, first), request(b, same)
	a.r.Stop()
	b.r.Stop()
	a.api.Append(map[string]any{"id": "evt_desk", "type": "form.cancelled", "data": map[string]any{"id": first, "sessionID": a.p.Session()}})
	a.do(t, func() error { return a.p.EndAsk(a.l) })
	next := ask(a)
	a.r.Start()
	b.r.Start()
	newA, newB := request(a, next), request(b, same)
	if oldA == newA || oldB == newB || next == first {
		t.Fatal("a request id was reused")
	}
	if a.r.Answer(oldA, "option:1") == nil || b.r.Answer(oldB, "option:1") == nil {
		t.Fatal("a retired phone request still accepts an answer")
	}
	// Chat can also answer by native id. A closed request or a request
	// from the other server must not even cause a POST.
	for _, target := range []string{first + "~" + a.p.Session(), same + "~" + b.p.Session()} {
		_, _ = a.r.Act("answer", target, map[string]any{"answers": map[string][]string{"q0": {"Red"}}})
	}
	if len(a.posts("/reply"))+len(b.posts("/reply")) != 0 {
		t.Fatal("a stale request sent an answer")
	}
	answer := func(s *oc2, request, id string) {
		t.Helper()
		if err := s.r.Answer(request, "option:2"); err != nil {
			t.Fatal(err)
		}
		path := "/api/session/" + s.p.Session() + "/form/" + id + "/reply"
		call := s.waitPost(t, path)
		var reply struct{ Answer map[string]string }
		if json.Unmarshal([]byte(call.Body), &reply) != nil || reply.Answer["q0"] != "Blue" ||
			call.Path != path || call.Status != 204 || len(s.posts("/reply")) != 1 {
			t.Fatalf("wrong answer route: %+v", s.posts("/reply"))
		}
		s.r.WaitPending(0, 5*time.Second)
	}
	answer(a, newA, next)
	if len(b.posts("/reply")) != 0 {
		t.Fatal("the other server received an answer")
	}
	answer(b, newB, same)
}

// The permission dialog has no reliable key for either decision. The
// restarted phone must answer the server's permission, not the screen.
func TestOpenCode2PermissionAfterRestart(t *testing.T) {
	t.Parallel()
	s := oc2Start(t, 174, nil, sessiongen.Turn{Say: 10})
	support.SettleUntil(s.r, 1)
	var id string
	s.do(t, func() (err error) { id, err = s.p.Ask(s.l, sessiongen.AskPermission); return err })
	old := s.r.WaitPending(1, 5*time.Second)[0]
	s.r.Restart()
	now := s.r.WaitPending(1, 5*time.Second)[0]
	if old.Inspection == nil || old.Inspection.Text != "echo hi > a.txt" || now.Inspection == nil || *old.Inspection != *now.Inspection {
		t.Fatalf("the command changed over restart: %+v to %+v", old.Inspection, now.Inspection)
	}
	if old.RequestID == now.RequestID || old.Title != now.Title || s.r.Answer(old.RequestID, "approve") == nil {
		t.Fatal("the permission was not offered afresh")
	}
	if err := s.r.Answer(now.RequestID, "deny"); err != nil {
		t.Fatal(err)
	}
	path := "/api/session/" + s.p.Session() + "/permission/" + id + "/reply"
	call := s.waitPost(t, path)
	var reply struct{ Decision string }
	if json.Unmarshal([]byte(call.Body), &reply) != nil || reply.Decision != "reject" ||
		call.Status != 204 || call.Path != path || len(s.posts("/reply")) != 1 {
		t.Fatalf("wrong permission answer: %+v", s.posts("/reply"))
	}
	s.r.Restart()
	support.WaitFor(t, s.r, "the conversation after the decision", support.HasPrompt(2))
	if len(s.r.Pending()) != 0 || question(s.r.Read(), id).Question != nil {
		t.Fatal("a closed permission came back")
	}
}
