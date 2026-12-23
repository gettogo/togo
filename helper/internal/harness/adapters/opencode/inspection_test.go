package opencode

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
)

func TestRecordedShellInspection2(t *testing.T) {
	recs := recorded2(t)
	at := indexOf(t, recs, "permission.asked", "7C4NfP4bD3rgmwKGOjO35KqdloGPUsVV")
	const id = "per_1b795f8510011Fzg5ty26Nuu2X~" + v2Session
	for _, records := range [][]harness.Record{recs[:at+1], recs} {
		m := NewEvents2(harness.Env{SessionID: "s_oc2", Cwd: "/tmp/work"})
		q := run(m, records).last()[id].Question
		if q == nil || q.Inspection == nil || q.Inspection.Text != "echo hi > a.txt" ||
			q.Inspection.Source != wire.SourceHook || q.Inspection.Kind != wire.SubjectCommand {
			t.Fatal("missing the original shell command")
		}
		// The save rule in this recording is the broader "echo *".
		if q.Questions[0].Options[1].Detail == "" || q.Approve != "once" {
			t.Fatal("missing scope for a persistent permission")
		}
	}

	var event event2
	var ask ev2
	if json.Unmarshal(recs[at].Data, &event) != nil || json.Unmarshal(event.Data, &ask) != nil || ask.Source == nil {
		t.Fatal("missing permission source")
	}
	for _, tc := range []struct {
		name   string
		change func(*ev2)
	}{
		{"two resources of another call", func(d *ev2) {
			d.Resources, d.Source = []string{"echo hi > a.txt", "echo again"}, &source2{Type: "tool", ID: "other", MessageID: d.Source.MessageID}
		}},
		{"pattern", func(d *ev2) { d.Resources = []string{"echo *"} }},
		{"different message", func(d *ev2) { d.Source = &source2{Type: "tool", ID: d.Source.ID, MessageID: "other"} }},
		{"unknown source", func(d *ev2) { d.Source = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewEvents2(harness.Env{SessionID: "s_oc2", Cwd: "/tmp/work"})
			run(m, recs[:at])
			d := ask
			tc.change(&d)
			items, _ := m.permission2(d, recs[at].At)
			if len(items) == 0 || items[0].Question.Inspection != nil {
				t.Fatal("unproven permission should remain a summary")
			}
		})
	}
}

func TestShellPatternMustMatchTheLiveInput(t *testing.T) {
	m := NewEvents(harness.Env{})
	m.setMain("s")
	const cmd = "  echo a\n\techo b  "
	send := func(raw string) []harness.Item {
		items, _ := m.Map(harness.Record{Data: json.RawMessage(raw)})
		return items
	}
	const call = `{"type":"message.part.updated","properties":{"part":{"sessionID":"s","messageID":"m","id":"p","callID":"c","type":"tool","tool":"bash","state":{"status":"running","input":{"command":"  echo a\n\techo b  "}}}}}`
	ask := func(patterns ...string) *wire.Inspection {
		b, _ := json.Marshal(patterns)
		items := send(`{"type":"permission.asked","properties":{"id":"per","sessionID":"s","permission":"bash","patterns":` + string(b) + `,"tool":{"messageID":"m","callID":"c"}}}`)
		if len(items) == 0 || items[0].Question == nil {
			t.Fatal("missing permission")
		}
		return items[0].Question.Inspection
	}
	if ask(cmd) != nil {
		t.Fatal("a pattern alone does not prove the command")
	}
	send(call)
	if i := ask(cmd); i == nil || i.Text != cmd || i.Source != wire.SourceHook || i.Kind != wire.SubjectCommand {
		t.Fatal("missing untrimmed shell command")
	}
	if ask(strings.TrimSpace(cmd)) != nil {
		t.Fatal("an ambiguous pattern looked exact")
	}
	send(strings.Replace(call, "running", "completed", 1))
	if ask(cmd) != nil {
		t.Fatal("a completed call supplied a later inspection")
	}
}
