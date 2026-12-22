package wire

import (
	"encoding/json"
	"testing"
)

func TestOnlyGoneCanNameAnotherApprovalOnTheWire(t *testing.T) {
	const old, next = "r_abcdefghij", "r_klmnopqrst"
	sid := "s_abcdefghij"
	for _, tc := range []struct{ resolution, replacement, want string }{
		{ResolutionGone, next, next},
		{ResolutionGone, "", ""},
		{ResolutionGone, old, ""},
		{ResolutionExpired, next, ""},
		{ResolutionPhone, next, ""},
		{ResolutionDesk, next, ""},
	} {
		body := ApprovalClosedEvent{
			RequestID: old, Resolution: tc.resolution, ReplacedBy: tc.replacement,
			Replaced: true, Retired: []string{"internal"},
		}
		raw, err := json.Marshal(Event{Kind: EventApprovalClosed, SessionID: &sid, Payload: body})
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		_, present := fields["replacedBy"]
		delete(fields, "replacedBy")
		if present != (tc.want != "") || len(fields) != 6 {
			t.Fatalf("wrong close fields for %+v: %s", tc, raw)
		}
		var got ApprovalClosedEvent
		if err := json.Unmarshal(raw, &got); err != nil || got.RequestID != old ||
			got.Resolution != tc.resolution || got.ReplacedBy != tc.want {
			t.Fatalf("round trip for %+v: %+v, %v", tc, got, err)
		}
	}
}
