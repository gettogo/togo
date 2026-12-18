package session_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/gettogo/togo/helper/internal/api"
	"github.com/gettogo/togo/helper/internal/session"
)

// A row the registry of starts leaves out of the hub's view (a start that
// ended, or a later one began) is refused: nothing is typed, and the raw
// row tmux gave is never used instead.
func TestASendToARowTheHubLeavesOutIsRefused(t *testing.T) {
	s := replyService(t)
	sess, out := teeSession(t, s)
	leaveOut := func([]session.Session) []session.Session { return nil }
	send := api.SendText(s, leaveOut)
	_, err := send(context.Background(), []byte(`{"id":"`+sess.ID+`","text":"go on","submit":true}`))
	var code *api.CodeError
	if !errors.As(err, &code) || code.Data == nil {
		t.Fatalf("send to a row left out: %v, want a refusal", err)
	}
	if got, _ := os.ReadFile(out); len(got) > 0 {
		t.Fatalf("typed %q into a start the hub leaves out", got)
	}
}
