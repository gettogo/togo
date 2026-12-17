package hub_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/gettogo/togo/helper/internal/hub"
	"github.com/gettogo/togo/helper/internal/starts"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A mute answered for a start a later one replaced is refused, and the
// hub neither keeps it nor publishes the late start.
func TestAMuteOfAReplacedStartIsRefused(t *testing.T) {
	e := newEnv(t)
	reg := starts.New()
	e.svc.Starts = reg
	e.hub = hub.New(e.svc, nil)
	e.api.Ext = e.hub.Methods()
	sess := e.createShell(t)
	reg.Begin(sess.ID, sess.Run+1)
	var events int
	e.hub.OnEvent(func(ev wire.Event) {
		if ev.Kind == wire.EventSession {
			events++
		}
	})
	_, rerr := e.api.Handle(context.Background(), wire.MethodSessionSetMute,
		json.RawMessage(`{"id":"`+sess.ID+`","muted":true}`))
	if rerr == nil {
		t.Fatal("a mute of a replaced start was answered")
	}
	if events != 0 {
		t.Fatalf("published the replaced start %d times", events)
	}
}
