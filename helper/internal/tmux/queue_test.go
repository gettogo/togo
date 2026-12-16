package tmux_test

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/tmux"
	"github.com/gettogo/togo/helper/internal/tmux/tmuxtest"
)

func TestQueueContinuityFollowsEachTerminal(t *testing.T) {
	c := tmuxtest.New(t)
	ctx := t.Context()
	const first, second = "s_abcdefghij", "s_bcdefghijk"
	for _, name := range []string{first, second} {
		if err := c.NewSession(ctx, tmux.NewSessionOpts{Name: name, Dir: t.TempDir(), Cols: 80, Rows: 24}); err != nil {
			t.Fatal(err)
		}
	}
	token := func(id string) string {
		t.Helper()
		got, err := c.QueueToken(ctx, id)
		if err != nil || got == "" {
			t.Fatal("missing queue token", err)
		}
		return got
	}
	a, b := token(first), token(second)
	if a == b || a != token(first) || b != token(second) {
		t.Fatal("queue identity changed without a handback")
	}
	if err := c.RetireQueue(ctx, first); err != nil {
		t.Fatal(err)
	}
	next := token(first)
	if a == next || b != token(second) {
		t.Fatal("handback should retire only the first target")
	}
	if err := c.RetireQueues(ctx); err != nil {
		t.Fatal(err)
	}
	if next == token(first) || b == token(second) {
		t.Fatal("a legacy-only startup left a queue eligible")
	}
}
