package opencode

import (
	"strconv"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

func TestQuestionOverSlotLimitIsForTheTerminal(t *testing.T) {
	for _, count := range []int{engine.MaxSlots, engine.MaxSlots + 1, harness.MaxQuestions + 1} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			m := NewEvents(harness.Env{SessionID: "s_oc"})
			m.Map(harness.Record{Data: []byte(`{"type":"tui.session.select","properties":{"sessionID":"ses_1"}}`)})
			fields := strings.Repeat(`{"question":"Which?"},`, count-1) + `{"question":"Last?"}`
			items, ops := m.Map(harness.Record{Data: []byte(`{"type":"question.asked","properties":{"id":"que_1","sessionID":"ses_1","questions":[` + fields + `]}}`)})
			if len(items) != 1 || items[0].Question == nil || len(ops) != 1 || ops[0].Row == nil {
				t.Fatal("lost the ask or its waiting row")
			}
			q, row := items[0].Question, ops[0].Row
			if len(q.Questions) != min(count, harness.MaxQuestions) ||
				count <= harness.MaxQuestions && q.Questions[count-1].Prompt != "Last?" {
				t.Fatal("dropped a question that would fit on the phone")
			}
			if count == engine.MaxSlots {
				if q.Answerable != nil && !*q.Answerable || len(row.Actions) != 1 || row.Actions[0].ID != harness.ActionAnswer {
					t.Fatal("the complete answer fits")
				}
			} else if q.Answerable == nil || *q.Answerable || len(row.Actions) != 0 ||
				row.Open == nil || row.Open.Kind != harness.OpenTerminal || row.Open.Ref != "s_oc" {
				t.Fatal("offered a partial answer instead of the terminal")
			}
		})
	}
}

// The recorded 2.x form has a default on each of the boolean, conditional
// choice, option list and integer. Only fields actually supplied may go
// into the HTTP reply, with their original types and option values.
func TestFormReplyKeepsTypesAndOmitsUnsubmittedDefaults(t *testing.T) {
	_, seen, _ := formsRun(t)
	qs := seen[formConditional][0].Question.Questions
	a, err := spec.Parse(AdapterFile2())
	if err != nil {
		t.Fatal(err)
	}
	body := a.Actions["answer"].Branch[1].HTTP.Body
	args := map[string]any{qs[0].ID: []string{"false"}}
	got, err := engine.Render(body, map[string]any{"answers": args})
	if err != nil || got != `{"answer": {"notify":false}}` {
		t.Fatal("omitted optional fields or an inactive field were filled from defaults")
	}
	args[qs[0].ID] = []string{"true"}
	args[qs[1].ID] = []string{qs[1].Options[1].ID}
	args[qs[2].ID] = []string{qs[2].Options[0].ID, qs[2].Options[1].ID}
	args[qs[3].ID] = []string{"  text\n"}
	args[qs[4].ID] = []string{"7"}
	got, err = engine.Render(body, map[string]any{"answers": args})
	if err != nil || got != `{"answer": {"channel":"chat","mac_note":"  text\n","notify":true,"retries":7,"targets":["ios","mac"]}}` {
		t.Fatal("answer changed a value, field name or type")
	}
}

func TestFormFieldsSharingAReplyKeyStayInTheTerminal(t *testing.T) {
	e := NewEvents2(harness.Env{SessionID: "s_oc", Cwd: "/tmp/work"})
	e.Map(harness.Record{Data: []byte(`{"id":"evt_1","type":"session.created","location":{"directory":"/tmp/work"},"data":{"sessionID":"ses_a"}}`)})
	items, ops := e.Map(condForm(`{"key":"value","type":"string","title":"First"},{"key":"value","type":"boolean","title":"Second"}`))
	if len(items) != 1 || items[0].Question == nil || len(items[0].Question.Questions) != 2 ||
		items[0].Question.Answerable == nil || *items[0].Question.Answerable ||
		len(ops) != 1 || ops[0].Row == nil || len(ops[0].Row.Actions) != 0 {
		t.Fatal("the later field could overwrite the first")
	}
}
