package codex

import (
	"errors"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/api"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/coverage"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire"
)

// An approval left waiting past its lifetime on the phone (the store's
// TTL, 10 minutes by default), while Codex still waits on the request:
// the approval the phone lists stays the same request, with a later
// expiry, and answering it after more than one lifetime reaches Codex.
// The approval is an ask the engine offers for the app-server's
// question; it is kept for as long as the question is open (issues #147
// and #166).
func TestCodexApprovalAnsweredAfterLifetime(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "codex/capability/needs.approvals")
	const ttl = time.Second
	c := codexStart(t, 87, func(o *enginetest.Options) { o.ApprovalTTL = ttl }, sessiongen.Turn{Say: 20})
	support.SettleUntil(c.r, 1)
	c.joined(t)
	id, release := c.approvalTurn(t)
	defer release()
	first := c.r.WaitPending(1, support.Quick)[0]
	// Answered just after its lifetime was renewed, never at the instant
	// it ends: the renewal and an answer then race.
	support.Eventually(t, support.Quick, "the approval to outlive its first lifetime", func() bool {
		ps := c.r.Pending()
		return len(ps) == 1 && ps[0].RequestID == first.RequestID && ps[0].ExpiresAt.After(first.ExpiresAt.Add(ttl/2))
	})
	if err := c.r.Answer(first.RequestID, wire.DecisionApprove); err != nil {
		t.Fatalf("the listed approval refused the answer after its lifetime: %v", err)
	}
	if got := c.reply(t, id); got["decision"] != "accept" || len(got) != 1 {
		t.Errorf("the answer sent %v, want {decision: accept}", got)
	}
}

// The helper's connection to the app-server drops, or the helper
// restarts, while Codex waits on an approval. The recordings show each
// server request sent once, to the clients there when it was made (the
// test server sends no request again), and the helper drops a question
// whose connection ended (adapters/codex/live.go:623): the approval
// closes, the phone's answer is refused and nothing is sent, so nothing
// is shown as answered that Codex did not get. Codex's terminal still
// has the request.
func TestCodexApprovalOnALostConnection(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"drop", "restart"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			c := codexStart(t, 89, nil, sessiongen.Turn{Say: 20})
			support.SettleUntil(c.r, 1)
			c.joined(t)
			id, release := c.approvalTurn(t)
			p := c.r.WaitPending(1, support.Quick)[0]
			resumes := len(c.s.CallsOf("thread/resume"))
			if how == "drop" {
				c.s.DropConns()
			} else {
				c.r.Restart()
			}
			support.Eventually(t, support.Quick, "the helper to join again", func() bool { return len(c.s.CallsOf("thread/resume")) > resumes })
			st := c.r.SettleUntil(support.Quick, func(st enginetest.State) bool { return len(c.r.Pending()) == 0 })
			if err := c.r.Answer(p.RequestID, wire.DecisionApprove); err == nil {
				t.Error("an approval whose request went with the connection took an answer")
			}
			for _, it := range support.Items(st, support.OfKind(harness.KindQuestion)) {
				if res, _ := c.r.Act("answer", it.ID, map[string]any{"answers": map[string][]string{"decision": {"accept"}}}); res.Result == harness.ResultApplied {
					t.Errorf("the question %s took an answer after its request went", it.ID)
				}
			}
			time.Sleep(200 * time.Millisecond)
			if r := c.s.Replies(); len(r) != 0 {
				t.Errorf("answers were sent: %+v", r)
			}
			if len(c.s.Pending()) != 1 {
				t.Errorf("Codex's request %d is no longer open: %+v", id, c.s.Pending())
			}
			// Answered in the terminal, the turn goes on and ends.
			c.s.AnswerAtDesk(id)
			release()
			c.r.SettleUntil(support.Quick, func(st enginetest.State) bool { return support.HasPrompt(2)(st) && !st.Mission.Summary.Working })
		})
	}
}

func busy(err error) bool {
	var ce *api.CodeError
	return errors.As(err, &ce) && ce.Code == rpc.CodeConflict
}
