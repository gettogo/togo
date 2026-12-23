package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

func TestFormVectors(t *testing.T) {
	paths, err := filepath.Glob("../../../../protocol/v1/workspace/fixtures/forms/*.json")
	if err != nil || len(paths) < 7 {
		t.Fatalf("got %d form vectors: %v", len(paths), err)
	}
	checkVectors(t, paths)
	for _, path := range paths {
		t.Run("answers/"+filepath.Base(path), func(t *testing.T) {
			checkFormTrace(t, path)
		})
	}
}

// The permission examples decode, and their receipts agree with Offered.
func TestPermissionVectors(t *testing.T) {
	paths, err := filepath.Glob("../../../../protocol/v1/workspace/fixtures/permissions/*.json")
	if err != nil || len(paths) < 2 {
		t.Fatalf("got %d permission vectors: %v", len(paths), err)
	}
	checkVectors(t, paths)
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var trace struct {
			Frames []struct {
				Params struct {
					Command
					Put Items
				}
				Result struct{ State string }
			}
		}
		if err := json.Unmarshal(raw, &trace); err != nil {
			t.Fatal(err)
		}
		requests := map[string]*Request{}
		for i, f := range trace.Frames {
			for _, it := range f.Params.Put {
				q := it.(*Request)
				requests[q.ID] = q
				if q.ResponseMode == "live" && len(q.Action.Offered(q.Choices)) != len(q.Choices) || (q.ResponseMode == "terminal") != (q.Unanswerable != "") {
					t.Fatalf("%s: request %s", filepath.Base(path), q.ID)
				}
			}
			if f.Params.Op != "answer" {
				continue
			}
			q := requests[f.Params.RequestID]
			offered := q.Unanswerable == "" && slices.ContainsFunc(q.Choices, func(c Choice) bool { return c.ID == f.Params.ChoiceID })
			if (trace.Frames[i+1].Result.State == "accepted") != offered {
				t.Fatalf("%s frame %d: %s", filepath.Base(path), i, trace.Frames[i+1].Result.State)
			}
		}
	}
}

// These fixtures include accepted and refused commands with the same
// schema. Check the semantic distinction against the revision displayed.
func checkFormTrace(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var trace struct {
		Frames []struct {
			Method string
			Params struct {
				Command
				Put Items
			}
			Result struct {
				Items    Items
				Reason   string
				Features []string
			}
		}
	}
	if err := json.Unmarshal(raw, &trace); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Base(path) == "legacy.json"
	if slices.Contains(trace.Frames[1].Result.Features, "forms.v1") == legacy {
		t.Fatal("unexpected negotiated features")
	}
	requests := make(map[string]*Request)
	for i, frame := range trace.Frames {
		for _, item := range slices.Concat(frame.Result.Items, frame.Params.Put) {
			request, ok := item.(*Request)
			if !ok {
				continue
			}
			if legacy {
				if request.Form != nil || len(request.Choices) == 0 || request.ResponseMode != "terminal" {
					t.Fatalf("frame %d exposed a partial decision", i)
				}
			} else if !request.Form.Valid() || len(request.Choices) != 0 {
				t.Fatalf("frame %d lost the form", i)
			}
			requests[request.Rev] = request
		}
		c := frame.Params.Command
		switch c.Op {
		case "answer":
			if legacy {
				if c.Answers != nil || c.ChoiceID == "" {
					t.Fatal("legacy answer changed")
				}
				continue
			}
			if c.Answers == nil || !ValidAnswers(*c.Answers) || c.ChoiceID != "" || c.Text != nil {
				t.Fatalf("frame %d lost the submitted shape", i)
			}
			request := requests[c.RequestRev]
			if request == nil {
				// The restart trace replays an answer whose old revision is gone.
				if filepath.Base(path) != "restart.json" || trace.Frames[i+1].Result.Reason != "not_sent" {
					t.Fatalf("missing request at frame %d", i)
				}
				continue
			}
			reason := trace.Frames[i+1].Result.Reason
			want := reason != "invalid_form" && reason != "terminal_only"
			if request.Form.Accepts(*c.Answers) != want {
				t.Fatalf("frame %d: expected form validity %t", i, want)
			}
		case "delivery.resolve":
			if !c.Form || c.ChoiceID != "" || c.Answers != nil || c.Text != nil {
				t.Fatalf("frame %d must resolve without resubmitting values", i)
			}
		}
	}
	if len(requests) == 0 {
		t.Fatal("no request decoded")
	}
}

func TestFormAnswerShape(t *testing.T) {
	limit := strings.Repeat("😺", 1024)
	for _, s := range []string{" ", "a\tb\n", limit} {
		if !ValidAnswers([]FieldAnswer{{QuestionID: "q", Text: s, OptionIDs: []string{s}}}) {
			t.Fatal("rejected a value within the byte and control bounds")
		}
	}
	for _, s := range []string{"", limit + "a", "\r", "a\x00b", "\u0085", "\xff"} {
		if ValidAnswers([]FieldAnswer{{QuestionID: "q", Text: s}}) || ValidAnswers([]FieldAnswer{{QuestionID: "q", OptionIDs: []string{s}}}) {
			t.Fatal("accepted an empty, oversized or invalid value")
		}
	}
	if ValidAnswers([]FieldAnswer{{Text: "a"}}) || ValidAnswers([]FieldAnswer{{QuestionID: "q", OptionIDs: []string{"x", "x"}}}) {
		t.Fatal("accepted an answer without a question or with a duplicate option")
	}
	if !ValidAnswers(nil) {
		t.Fatal("empty form submission rejected")
	}
	var f Form
	var answers []FieldAnswer
	for n := range 65 {
		id := strconv.Itoa(n)
		f.Questions = append(f.Questions, harness.Question{ID: id, Prompt: "Repeat", AllowText: true})
		answers = append(answers, FieldAnswer{QuestionID: id, Text: "same"})
		if want := n < 64; f.Valid() != want || ValidAnswers(answers) != want || f.Accepts(answers) != want {
			t.Fatalf("unexpected result at %d questions", n+1)
		}
	}
}

func TestFormOrderAndIdentity(t *testing.T) {
	options := []harness.Choice{{ID: "text", Label: "Same"}, {ID: "x", Label: "Same"}}
	f := Form{Questions: []harness.Question{
		{ID: "q#1", Prompt: "Pick", Options: options, AllowText: true, Multi: true},
		{ID: "q[2]", Prompt: "Pick", Options: options, AllowText: true},
	}}
	first := FieldAnswer{QuestionID: "q#1", OptionIDs: []string{"text", "x"}, Text: "x"}
	second := FieldAnswer{QuestionID: "q[2]", OptionIDs: []string{"text"}}
	if !f.Accepts([]FieldAnswer{first, second}) || !f.Accepts([]FieldAnswer{{QuestionID: "q#1", Text: "text"}, second}) {
		t.Fatal("opaque IDs, repeated labels or separate typed text lost")
	}
	for _, a := range [][]FieldAnswer{
		{first}, {second, first}, {first, first}, {first, second, second},
		{{QuestionID: "q#1", OptionIDs: []string{"x", "text"}}, second},
		{{QuestionID: "q#1", OptionIDs: []string{"Same"}}, second},
		{first, {QuestionID: "q[2]", OptionIDs: []string{"text"}, Text: "custom"}},
		{first, {QuestionID: "other", Text: "custom"}},
	} {
		if !ValidAnswers(a) || f.Accepts(a) {
			t.Fatal("a well-shaped but invalid form must be refused at admission")
		}
	}
}

func TestFormDependenciesUseOnlyActiveSubmittedValues(t *testing.T) {
	optional := false
	f := Form{Questions: []harness.Question{
		{ID: "a", Prompt: "A", AllowText: true, Required: &optional, Default: []string{"yes"}},
		{ID: "b", Prompt: "B", AllowText: true, Default: []string{"next"}, When: &harness.QuestionWhen{Question: "a", Equals: []string{"yes", "true"}}},
		{ID: "c", Prompt: "C", AllowText: true, When: &harness.QuestionWhen{Question: "b", Equals: []string{"next"}}},
	}}
	yes := FieldAnswer{QuestionID: "a", Text: "true"}
	space := FieldAnswer{QuestionID: "a", Text: "true "}
	b := FieldAnswer{QuestionID: "b", Text: "next"}
	c := FieldAnswer{QuestionID: "c", Text: "done"}
	if !f.Accepts(nil) || !f.Accepts([]FieldAnswer{space}) || !f.Accepts([]FieldAnswer{yes, b, c}) {
		t.Fatal("failed to evaluate exact values in order")
	}
	for _, a := range [][]FieldAnswer{{b, c}, {c}, {space, b, c}, {yes}, {yes, b}} {
		if f.Accepts(a) {
			t.Fatal("used an inactive field or filled a missing one from its default")
		}
	}
}

func TestDamagedFormDefinition(t *testing.T) {
	q := harness.Question{ID: "a", Prompt: "A", Options: []harness.Choice{{ID: "1", Label: "One"}}}
	for _, fields := range [][]harness.Question{
		nil, {q, q}, {{ID: ""}}, {{ID: "b", Options: []harness.Choice{{ID: ""}}}},
		{{ID: "b", Options: []harness.Choice{{ID: "1"}, {ID: "1", Label: "different"}}}},
		{{ID: "b", When: &harness.QuestionWhen{Question: "a", Equals: []string{"1"}}}, q},
		{q, {ID: "b", When: &harness.QuestionWhen{Question: "b", Equals: []string{"1"}}}},
		{q, {ID: "b", When: &harness.QuestionWhen{Question: "a"}}},
		{q, {ID: "b", When: &harness.QuestionWhen{Question: "a", Equals: []string{"1", "1"}}}},
		{q, {ID: "b", Default: []string{"absent"}}},
		{q, {ID: "b", AllowText: true, Default: []string{"1", "2"}}},
	} {
		f := Form{Questions: fields}
		if f.Valid() || f.Accepts(nil) {
			t.Fatal("damaged form remained actionable")
		}
	}
}

func TestFormRecordRecovery(t *testing.T) {
	const good = `{"kind":"request","id":"q","rev":"1","conversationId":"c","generation":"g","runId":"r","state":"open","responseMode":"live","question":"Choose","action":{"kind":"question","target":"project"},"form":{"questions":[
		{"id":"a","prompt":"Pick","options":[{"id":"x","label":"X"}],"multi":false,"allowText":true},
		{"id":"b","prompt":"Explain","options":[],"multi":false,"allowText":true,"when":{"question":"a","equals":["x"]}}
	]}}`
	for _, edit := range [][2]string{
		{`"form":`, `"choices":null,"form":`},
		{`"form":`, `"choices":[{"id":"x","label":"X"}],"form":`},
		{`"kind":"question"`, `"kind":"approval"`},
		{`"target":"project"`, `"target":"project","command":""`},
		{`"live"`, `"message"`},
		{`"open"`, `"answered","outcome":{"decision":"allowed"}`},
		{`"open"`, `"answered","outcome":{"decision":"answered","choiceId":"x"}`},
		{`"multi":false,`, ``},
		{`"allowText":true`, `"allowText":null`},
		{`"prompt":"Pick",`, ``},
		{`,"label":"X"`, ``},
		{`"label":"X"`, `"label":null`},
		{`"label":"X"`, `"label":"X","detail":null`},
		{`"question":"a",`, ``},
		{`,"equals":["x"]`, ``},
		{`"equals":["x"]`, `"equals":[null]`},
		{`"equals":["x"]`, `"equals":["x",null]`},
		{`"allowText":true`, `"allowText":true,"default":[null]`},
		{`"multi":false`, `"multi":false,"secret":true`},
	} {
		bad := strings.Replace(good, edit[0], edit[1], 1)
		var items Items
		if err := json.Unmarshal([]byte("["+bad+","+good+"]"), &items); err != nil {
			t.Fatal(err)
		}
		if _, ok := items[0].(*Unreadable); !ok {
			t.Fatalf("malformed request survived replacing %s", edit[0])
		}
		if _, ok := items[1].(*Request); !ok {
			t.Fatal("damaged row poisoned sibling")
		}
	}
}

func TestSecretIsTerminalOnlyEvenWhenInactive(t *testing.T) {
	no := false
	f := Form{Questions: []harness.Question{
		{ID: "a", Prompt: "A", AllowText: true},
		{ID: "b", Prompt: "B", AllowText: true, Secret: true, Required: &no, When: &harness.QuestionWhen{Question: "a", Equals: []string{"yes"}}},
	}}
	if !f.Valid() || !f.Secret() || f.Accepts([]FieldAnswer{{QuestionID: "a", Text: "no"}}) {
		t.Fatal("secret form accepted an ordinary subset")
	}
	f.Questions[0].Default = []string{"no"}
	if f.Valid() {
		t.Fatal("secret form retained a default")
	}
	f.Questions[0].Default = nil
	f.Questions[1].Options = []harness.Choice{{ID: "o", Label: "O"}}
	if f.Valid() {
		t.Fatal("secret field retained options")
	}
	f.Questions[1].Options = nil
	body := &harness.QuestionBody{Questions: f.Questions, Answerable: &no}
	msg := Message{RequestID: "q", Item: &harness.Item{ID: "it", Kind: harness.KindQuestion, At: time.Now(), Seq: 1, Question: body}}
	if !readableHarness(&msg) {
		t.Fatal("redacted question lost")
	}
	body.Answered = map[string][]string{"a": {"no"}}
	if readableHarness(&msg) {
		t.Fatal("secret form retained an answer")
	}
	body.Answered = map[string][]string{"a": {}}
	if !readableHarness(&msg) {
		t.Fatal("closure without answer values lost")
	}
	body.Answerable = nil
	if readableHarness(&msg) {
		t.Fatal("secret item offered for answering")
	}
}
