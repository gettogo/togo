package workspace

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

func TestMixedBatch(t *testing.T) {
	data, err := os.ReadFile("../../../../protocol/v1/workspace/receive/mixed.json")
	if err != nil {
		t.Fatal(err)
	}
	var frame struct {
		Params Event `json:"params"`
	}
	if err = json.Unmarshal(data, &frame); err != nil {
		t.Fatal(err)
	}
	batch := frame.Params
	if batch.Cursor != "p71" || len(batch.Put) != 5 {
		t.Fatal("lost batch")
	}
	for i, want := range map[int]Identity{1: {"future", "unknown", "1"}, 2: {"request", "q2", "2"}, 3: {"message", "rich14", "1"}} {
		u, ok := batch.Put[i].(*Unreadable)
		if !ok || u.Identity != want {
			t.Errorf("%d: got %#v, want unreadable %v", i, batch.Put[i], want)
		}
	}
	for _, i := range []int{0, 4} {
		if _, ok := batch.Put[i].(*Message); !ok {
			t.Errorf("lost valid item %d", i)
		}
	}
	if _, ok := batch.Put[2].(*Request); ok {
		t.Fatal("damaged answer must invalidate the previous decision")
	}
}

func TestWithdrawalReasonBelongsToACommand(t *testing.T) {
	const good = `{"kind":"message","id":"m","rev":"2","conversationId":"c","author":"user","position":"1","at":"2026-12-16T10:00:00Z","commandId":"k","state":"withdrawn","body":"hello","reason":"Check the input."}`
	for _, raw := range []string{good, strings.Replace(good, "withdrawn", "complete", 1),
		strings.Replace(good, "user", "agent", 1), strings.Replace(good, `"commandId":"k",`, "", 1)} {
		var items Items
		if err := json.Unmarshal([]byte("["+raw+"]"), &items); err != nil {
			t.Fatal(err)
		}
		m, ok := items[0].(*Message)
		if ok != (raw == good) || ok && m.Reason != "Check the input." {
			t.Fatalf("unexpected message: %#v", items[0])
		}
	}
}

func TestAppendText(t *testing.T) {
	m := Message{Identity: Identity{"message", "a", "1"}, State: "streaming", Item: &harness.Item{Kind: "assistant", Assistant: &harness.TextBody{Text: "Δ", Partial: true}}}
	a := Append{ID: "a", PreviousRev: "1", Rev: "2", Offset: 2, Text: "abc"}
	wrong := a
	wrong.Offset = 1
	if wrong.Apply(&m) || m.Rev != "1" {
		t.Fatal("bad UTF-8 offset should require a full record")
	}
	if !a.Apply(&m) || m.Rev != "2" || m.Item.Assistant.Text != "Δabc" {
		t.Fatal("append failed")
	}
	if a.Apply(&m) || m.Item.Assistant.Text != "Δabc" {
		t.Fatal("duplicate tail")
	}
	wrong = a
	wrong.Offset = 5
	if wrong.Apply(&m) {
		t.Fatal("wrong revision should require a full record")
	}
}

func TestAppendBoundAndFinal(t *testing.T) {
	text := strings.Repeat("x", harness.MaxItemText-1)
	m := Message{Identity: Identity{"message", "a", "1"}, State: "streaming", Item: &harness.Item{Kind: harness.KindThinking, Thinking: &harness.TextBody{Text: text, Partial: true}}}
	a := Append{ID: "a", PreviousRev: "1", Rev: "2", Offset: len(text), Text: "Δ"}
	if a.Apply(&m) || m.Rev != "1" || m.Item.Thinking.Text != text {
		t.Fatal("oversized text tail changed the message")
	}
	a.Text = "x"
	m.State = "complete"
	if a.Apply(&m) {
		t.Fatal("extended final message")
	}
	m.State = "streaming"
	if !a.Apply(&m) {
		t.Fatal("rejected text exactly at the limit")
	}
}

func TestDamagedDecision(t *testing.T) {
	const good = `{"kind":"request","id":"q","rev":"1","conversationId":"c","generation":"g","runId":"r","state":"open","responseMode":"live","question":"Run tests?","action":{"kind":"command","target":"project","command":"go test"},"choices":[{"id":"a","label":"Accept"}]}`
	for _, bad := range []string{strings.Replace(good, `"go test"`, `""`, 1), strings.Replace(good, `"open"`, `"unknown"`, 1), strings.Replace(good, `"Accept"`, `""`, 1)} {
		var values Items
		if err := json.Unmarshal([]byte("["+good+","+bad+"]"), &values); err != nil {
			t.Fatal(err)
		}
		if _, ok := values[0].(*Request); !ok {
			t.Fatal("lost valid request")
		}
		if _, ok := values[1].(*Unreadable); !ok {
			t.Fatal("damaged decision stayed actionable")
		}
	}
}

// A settled receipt and an answered request's outcome are read as they
// are; one that breaks their rules is unreadable, never actionable.
func TestSettledAnswersAndOutcomes(t *testing.T) {
	const request = `{"kind":"request","id":"q","rev":"1","conversationId":"c","generation":"g","runId":"r","state":"answered","responseMode":"live","question":"Run tests?","action":{"kind":"command","target":"project","command":"go test"},"choices":[{"id":"a","label":"Accept"},{"id":"d","label":"Deny"}],"outcome":{"decision":"denied","choiceId":"d"}}`
	const settled = `{"kind":"receipt","id":"k","rev":"2","state":"settled","reason":"closed_otherwise","requestId":"q"}`
	good := []string{request, settled,
		strings.Replace(request, `,"choiceId":"d"`, ``, 1),
		strings.Replace(settled, `closed_otherwise`, `closed_as_sent`, 1),
		strings.Replace(settled, `closed_otherwise`, `closed_unknown`, 1)}
	bad := []string{
		strings.Replace(request, `"state":"answered"`, `"state":"expired"`, 1),
		strings.Replace(request, `"denied"`, `"maybe"`, 1),
		strings.Replace(request, `"choiceId":"d"`, `"choiceId":"x"`, 1),
		strings.Replace(settled, `"reason":"closed_otherwise"`, `"reason":"delivery_unknown"`, 1),
		strings.Replace(settled, `,"reason":"closed_otherwise"`, ``, 1)}
	for _, raw := range good {
		var values Items
		if err := json.Unmarshal([]byte("["+raw+"]"), &values); err != nil {
			t.Fatal(err)
		}
		if _, ok := values[0].(*Unreadable); ok {
			t.Errorf("%s was unreadable", raw)
		}
	}
	for _, raw := range bad {
		var values Items
		if err := json.Unmarshal([]byte("["+raw+"]"), &values); err != nil {
			t.Fatal(err)
		}
		if _, ok := values[0].(*Unreadable); !ok {
			t.Errorf("%s was readable", raw)
		}
	}
}
