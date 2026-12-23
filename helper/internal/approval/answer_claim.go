package approval

import (
	"context"
	"slices"
)

// The workspace claims its effect before it takes a last look. Only the
// send path can say when that claim becomes a possible delivery.
type answerClaimKey struct{}
type answerClaim struct {
	id    string // the helper-generated opaque effect id, never the client's command
	start func() error
	after []func(bool)
}

// WithAnswerClaim is used by a single synchronous answer. Commit a
// definite non-send to the workspace before releasing its shared mark.
// A crash in between leaves a stale mark that startup can identify.
func WithAnswerClaim(ctx context.Context, effect string, start func() error) (context.Context, func(bool)) {
	c := &answerClaim{id: effect, start: start}
	return context.WithValue(ctx, answerClaimKey{}, c), func(recorded bool) {
		for _, f := range c.after {
			f(recorded)
		}
	}
}

func claimOf(ctx context.Context) *answerClaim {
	c, _ := ctx.Value(answerClaimKey{}).(*answerClaim)
	if c == nil {
		return &answerClaim{}
	}
	return c
}

func afterReceipt(ctx context.Context, f func(bool)) {
	c := claimOf(ctx)
	if c.id == "" {
		f(true)
		return
	}
	c.after = append(c.after, f)
}

// startAnswer follows a durable mark and precedes the first side effect.
// Phone replies have no workspace claim.
func startAnswer(ctx context.Context) error {
	if start := claimOf(ctx).start; start != nil {
		return start()
	}
	return nil
}

// AnswerMarked looks only at the startup snapshot. Reconciliation may
// close a restored prompt before the workspace reads its prior claims.
func (s *Store) AnswerMarked(effect string) bool { return s.restoredClaims[effect] }

func (s *Store) rememberClaim(id string) {
	if id != "" {
		if s.restoredClaims == nil {
			s.restoredClaims = map[string]bool{}
		}
		s.restoredClaims[id] = true
	}
}

// ReconcileWithdrawals runs before the daemon serves answers. Consult
// only effects named by restored marks, never a whole receipt history.
// A missing effect, older database or phone-only mark proves nothing.
func (s *Store) ReconcileWithdrawals(ctx context.Context, withdrawn func(context.Context, string) (bool, error)) error {
	cleared := map[string]bool{}
	for id := range s.restoredClaims {
		yes, err := withdrawn(ctx, id)
		if err != nil {
			return err
		}
		if yes {
			cleared[id] = true
		}
	}
	if len(cleared) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.marks = slices.DeleteFunc(s.marks, func(m questionMark) bool { return cleared[m.Claim] })
	for _, e := range s.entries {
		if cleared[e.claim] {
			e.claim, e.doubt, e.screen = "", false, false
		}
	}
	s.saveLocked()
	return nil
}
