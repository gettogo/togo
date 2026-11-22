package filefed

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/coverage"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

// A question the agent's file shows open stays an approval the phone can
// answer past the approval lifetime (10 minutes by default): the same
// request, with a later expiry, until the agent's question is answered or
// gone. File-fed agents offer their questions as the engine's own asks, as
// Codex's server requests are (issues #147 and #166). Cline stands for them:
// the session generator has no question for OMP.
func TestClineQuestionApprovalOutlivesItsLifetime(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "cline/capability/needs.questions")
	const ttl = time.Second
	e := support.NewEnv(t, 10*time.Minute)
	extra := map[int]sessiongen.ClineTurn{
		2: {Question: &sessiongen.ClineQuestion{Question: "Which language?", Options: []string{"Go", "Rust"}, Open: true}},
	}
	if _, err := sessiongen.Write(e.Home, &sessiongen.Cline{Extra: extra}, sessiongen.Script{Seed: 51, Start: e.Start, Cwd: e.Cwd,
		Turns: []sessiongen.Turn{{Say: 20, Tools: 1, Output: 20}, {Tools: 1, Output: 20}}}); err != nil {
		t.Fatal(err)
	}
	r := e.RigMod(t, "cline", func(o *enginetest.Options) { o.ApprovalTTL = ttl })
	r.Hub("working")
	first := r.WaitPending(1, support.Quick)[0]
	support.Eventually(t, support.Quick, "the approval to outlive its first lifetime", func() bool {
		ps := r.Pending()
		return len(ps) == 1 && ps[0].RequestID == first.RequestID && ps[0].ExpiresAt.After(first.ExpiresAt.Add(ttl/2))
	})
	if err := r.Answer(first.RequestID, "option:1"); err != nil {
		t.Fatalf("the listed approval refused the answer after its lifetime: %v", err)
	}
}
