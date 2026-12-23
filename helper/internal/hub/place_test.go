package hub_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/wire"
)

// One approval reaches two apps at once, in the snapshot and as an event:
// the one that shows where a command runs is sent it, and to the other the
// request reads as cut.
func TestEachAppIsSentThePlaceItAskedFor(t *testing.T) {
	e := newEnv(t)
	id := "s_aaaaaaaaaa"
	open := func(request string) {
		i := &wire.Inspection{Kind: wire.SubjectCommand, Text: "make", Source: wire.SourceDialog, Elsewhere: true,
			Place: wire.Place{Cwd: "/usr/local", Env: wire.NewCallEnv([]wire.CallVar{{Name: "A"}})}}
		e.hub.Publish(wire.EventApprovalOpen, &id, wire.ApprovalOpenEvent{Approval: wire.Approval{RequestID: request, SessionID: &id, Inspection: i}})
	}
	open("r_aaaaaaaaaa")
	apps := map[bool]*client{false: e.dialBuffered(t, 16), true: e.dialBuffered(t, 16, wire.CapCallPlace)}
	check := func(placed bool, what, sent string) {
		if strings.Contains(sent, `"cwd":"/usr/local","env":[{"name":"A","value":""}]`) != placed ||
			strings.Contains(sent, `"omittedUnknown":true`) == placed {
			t.Errorf("placed %v, %s: %s", placed, what, sent)
		}
	}
	for placed, c := range apps {
		raw, _ := json.Marshal(c.call(wire.MethodEventsSubscribe, map[string]any{}))
		check(placed, "snapshot", string(raw))
	}
	open("r_bbbbbbbbbb")
	for placed, c := range apps {
		raw, _ := json.Marshal(c.next())
		check(placed, "event", string(raw))
	}
}
