package rpc

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/inspection"
	jsonrpc "github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// A stream that agreed to callplace.v1 is sent where a command runs, in a
// snapshot and in an event, and may agree to it. To any other the request
// comes as cut with its deny, and an approval is refused with the reason.
func TestWhereACommandRunsIsNegotiated(t *testing.T) {
	f := newFixture(t)
	gen := f.conversation("c1")
	streams := map[bool]*client{}
	for _, placed := range []bool{false, true} {
		c := f.dial(true)
		c.hello(true)
		want := []string{"forms.v1"}
		if placed {
			want = append(want, "callplace.v1")
		}
		var opened workspace.Opened
		c.call("workspace.open", workspace.Open{Features: want, MaxFrame: minFrame}).ok(t, &opened)
		if !slices.Equal(opened.Features, want) {
			t.Fatal(opened.Features)
		}
		_, before := c.snapshot()
		c.call("workspace.follow", workspace.Follow{After: before}).ok(t, nil)
		streams[placed] = c
	}
	place := wire.Place{Cwd: "/usr/local", Env: wire.NewCallEnv([]wire.CallVar{{Name: "TOKEN", Value: "[redacted]"}, {Name: "EMPTY"}}), PlaceRedacted: true}
	if err := f.db.RecordReading(context.Background(), store.Reading{ConversationID: "c1",
		Runs: []store.RunUpdate{{Native: "r", Phase: "waiting", StartedAt: time.Now()}},
		Requests: []store.RequestUpdate{{Native: "q", RunNative: "r", State: "open", ResponseMode: "live", Question: "Allow bash?",
			Action:  workspace.Action{Kind: "command", Target: "app", Command: "make", Source: wire.SourceDialog, Place: place, Elsewhere: true},
			Choices: []workspace.Choice{{ID: "1", Label: "Approve", Role: workspace.RoleAllow}, {ID: "3", Label: "Deny", Role: workspace.RoleDeny}}}},
	}); err != nil {
		t.Fatal(err)
	}
	for _, placed := range []bool{false, true} {
		c := streams[placed]
		var event workspace.Event
		if err := json.Unmarshal(c.event(), &event); err != nil {
			t.Fatal(err)
		}
		items, _ := c.snapshot()
		var q *workspace.Request
		for _, set := range []workspace.Items{event.Put, items} {
			q = nil
			for _, it := range set {
				if r, ok := it.(*workspace.Request); ok {
					q = r
				}
			}
			if q == nil || q.Action.Elsewhere {
				t.Fatalf("placed %v: %+v", placed, q)
			}
			switch {
			case placed && (q.Action.Place != place || q.Action.OmittedBytes != 0 || len(q.Choices) != 2):
				t.Errorf("sent %+v", q)
			case !placed && (q.Action.Place != wire.Place{} || q.Action.OmittedBytes != 1 || len(q.Choices) != 1 || q.Choices[0].Role != workspace.RoleDeny):
				t.Errorf("without the feature sent %+v", q)
			}
		}
		if placed {
			continue // answered below, once
		}
		var receipt workspace.Receipt
		c.call("workspace.command", workspace.Command{CommandID: "old", Op: "answer", ConversationID: "c1", Generation: gen, RunID: q.RunID,
			RequestID: q.ID, RequestRev: q.Rev, ChoiceID: "1"}).ok(t, &receipt)
		if receipt.State != "refused" || receipt.Reason != inspection.NotShownPlace {
			t.Errorf("approved unseen: %+v", receipt)
		}
		streams[true].call("workspace.command", workspace.Command{CommandID: "new", Op: "answer", ConversationID: "c1", Generation: gen, RunID: q.RunID,
			RequestID: q.ID, RequestRev: q.Rev, ChoiceID: "1"}).ok(t, &receipt)
		if receipt.State != "accepted" {
			t.Errorf("refused what it shows: %+v", receipt)
		}
		streams[true].event() // the claim
		return
	}
}

// A tool's row names the same place, to the same streams and in every view:
// a reader refuses a record with a field it does not know.
func TestAToolsPlaceIsNegotiatedToo(t *testing.T) {
	f := newFixture(t)
	f.conversation("c1")
	at := time.Unix(1795147091, 0).UTC()
	recordItem(t, f, "c1", "t1", &harness.Item{ID: "t1", Seq: 1, Kind: harness.KindTool, At: at, Tool: &harness.ToolBody{CallID: "t1", Name: "bash", Title: "Run make",
		Category: harness.ToolShell, State: harness.StateOK, Started: at, Ended: &at, Cwd: "/usr/local", Env: []harness.CallVar{{Name: "A", Value: "1"}}, PlaceCut: true}})
	for _, placed := range []bool{false, true} {
		c := f.dial(true)
		c.hello(true)
		features := []string{}
		if placed {
			features = append(features, "callplace.v1")
		}
		c.call("workspace.open", workspace.Open{Features: features, MaxFrame: 1 << 20}).ok(t, nil)
		items, _ := c.snapshot()
		id := ""
		for _, it := range items {
			if m, ok := it.(*workspace.Message); ok {
				id = m.ID
			}
		}
		for _, view := range []workspace.Read{{View: "snapshot"}, {View: "messages", ConversationID: "c1", Direction: "after"}, {View: "message", ConversationID: "c1", MessageID: id}} {
			var raw json.RawMessage
			c.call("workspace.read", view).ok(t, &raw)
			for _, field := range []string{`"cwd"`, `"env"`, `"placeCut"`} {
				if strings.Contains(string(raw), field) != placed {
					t.Errorf("placed %v, %s: %s in %s", placed, view.View, field, raw)
				}
			}
		}
	}
}

// 64 variables of the greatest size do not fit a frame. What is sent of
// them does, and says that it is cut.
func TestTheLargestPlaceFitsAFrame(t *testing.T) {
	q := largestRequest()
	vars := q.Action.Env.Vars()
	if !q.Action.PlaceCut || q.Action.Whole() || len(vars) == 0 || len(vars) == inspection.MaxPlaceVars {
		t.Fatalf("%d variables, cut %v", len(vars), q.Action.PlaceCut)
	}
	b, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `\u003c`) || len(b) > maxRecord || minFrame > jsonrpc.MaxFrame {
		t.Errorf("a request of %d bytes, a record of %d, a frame of %d", len(b), maxRecord, minFrame)
	}
	a := wire.Approval{Inspection: &wire.Inspection{Kind: wire.SubjectCommand, Text: q.Action.Command, Source: wire.SourceDialog, Place: q.Action.Place}}
	if b, err = json.Marshal(a); err != nil || len(b) > jsonrpc.MaxFrame/2 {
		t.Errorf("an approval of %d bytes: %v", len(b), err)
	}
}
