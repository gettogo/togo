package terminal

import (
	"reflect"
	"slices"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// Feed each adapter its native ask. In particular, the OpenCode 2 question
// tool omits required in testdata/v2/events.sse. Its mapper sets false,
// although a person on 560812e7 could still pick Red or Blue.
func legacyAdapterAsk(t *testing.T, adapter, fields string) harness.Item {
	t.Helper()
	var mapper string
	var frames []string
	switch adapter {
	case "claude":
		mapper = "claude.transcript"
		frames = []string{`{"type":"assistant","uuid":"a1","timestamp":"2026-11-07T10:00:00Z","message":{"id":"m1","role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"AskUserQuestion","input":{"questions":[` + fields + `]}}]}}`}
	case "codex":
		mapper = "codex.appserver"
		frames = []string{`{"id":7,"method":"item/tool/requestUserInput","params":{"threadId":"t","turnId":"turn-1","itemId":"ask-1","questions":[` + fields + `]}}`}
	case "opencode":
		mapper = "opencode.events"
		frames = []string{
			`{"type":"tui.session.select","properties":{"sessionID":"ses_a"}}`,
			`{"type":"question.asked","properties":{"id":"que_1","sessionID":"ses_a","questions":[` + fields + `]}}`,
		}
	case "opencode2":
		mapper = "opencode2.events"
		frames = []string{
			`{"id":"evt_1","type":"session.created","location":{"directory":"/tmp/work"},"data":{"sessionID":"ses_a"}}`,
			`{"id":"evt_2","created":1794684255500,"type":"form.created","location":{"directory":"/tmp/work"},"data":{"form":{"id":"frm_1","sessionID":"ses_a","metadata":{"kind":"question"},"fields":[` + fields + `]}}}`,
		}
	}
	var records []harness.Record
	for _, frame := range frames {
		records = append(records, harness.Record{At: t0, Source: "transcript", Data: []byte(frame)})
	}
	for _, batch := range mapped(t, "s", mapper, harness.Env{SessionID: "s", Cwd: "/tmp/work"}, records) {
		for _, it := range batch.Items {
			if it.Kind == harness.KindQuestion && it.Question != nil {
				return it
			}
		}
	}
	t.Fatalf("%s emitted no question", adapter)
	return harness.Item{}
}

func TestLegacyAdapterChoiceOffers(t *testing.T) {
	const options = `"question":"Colour?","options":[{"label":"Red"},{"label":"Blue"}]`
	const colour = `"key":"q0","title":"Colour?","type":"string","options":[{"value":"Red","label":"Red"},{"value":"Blue","label":"Blue"}],"custom":true`
	const flag = `"key":"notify","title":"Notify?","type":"boolean"`
	for _, tc := range []struct {
		name, adapter, fields string
		pick                  string // A real pick accepted by the old stream, or none.
		form, live            bool   // What a stream negotiating forms sees.
	}{
		{"single", "claude", `{` + options + `,"multiSelect":false}`, "opt2", false, true},
		{"multi", "claude", `{` + options + `,"multiSelect":true}`, "", true, true},
		{"single", "codex", `{"id":"colour","isOther":true,` + options + `}`, "Blue", false, true},
		{"two fields", "codex", `{"id":"colour",` + options + `},{"id":"why","question":"Why?"}`, "", true, true},
		{"single", "opencode", `{` + options + `,"custom":true}`, "Blue", false, true},
		{"multi", "opencode", `{` + options + `,"multiple":true}`, "", true, true},
		{"required", "opencode2", `{` + colour + `,"required":true}`, "Blue", false, true},
		{"omitted required", "opencode2", `{` + colour + `}`, "Blue", true, true},
		{"optional boolean", "opencode2", `{` + flag + `,"required":false}`, "false", true, true},
		{"default only", "opencode2", `{` + colour + `,"required":true,"default":"Red"}`, "Blue", true, true},
		{"optional default", "opencode2", `{` + flag + `,"required":false,"default":true}`, "false", true, true},
		{"no real pick", "opencode2", `{"key":"note","title":"Note?","type":"string","default":"initial"}`, "", true, true},
		{"multi", "opencode2", `{"key":"tags","title":"Tags?","type":"multiselect","options":[{"value":"a","label":"A"},{"value":"b","label":"B"}]}`, "", true, true},
		{"condition", "opencode2", `{` + flag + `,"required":true},{` + colour + `,"when":[{"key":"notify","op":"eq","value":true}]}`, "", true, true},
		// A condition requires an earlier visible field. When that field
		// is hidden, the mapper drops When but marks the ask unanswerable.
		{"unsupported condition", "opencode2", `{` + flag + `,"hidden":true},{` + colour + `,"when":[{"key":"notify","op":"eq","value":true}]}`, "", true, false},
	} {
		t.Run(tc.adapter+"/"+tc.name, func(t *testing.T) {
			it := legacyAdapterAsk(t, tc.adapter, tc.fields)
			s := legacyAdapterStore(t, tc.adapter, it)
			old := legacyAdapterSnapshot(t, s, false, tc.pick != "")
			current := legacyAdapterSnapshot(t, s, true, tc.live)
			if old.ID != current.ID || old.Rev != current.Rev || old.Form != nil || len(old.Choices) == 0 {
				t.Fatal("projections lost the shared request or its legacy choices")
			}
			if tc.form {
				if len(current.Choices) != 0 || !reflect.DeepEqual(current.Form, QuestionForm(it.Question.Questions)) {
					t.Fatal("negotiated stream lost the complete form")
				}
			} else if current.Form != nil || !reflect.DeepEqual(current.Choices, old.Choices) {
				t.Fatal("ordinary scalar choices changed")
			}
			pick := old.Choices[0].ID
			if tc.pick != "" {
				pick = tc.pick
				options := it.Question.Questions[0].Options
				if len(options) != 2 || options[1].ID != pick || len(old.Choices) < len(options) {
					t.Fatal("legacy pick missing")
				}
				for i, o := range options {
					c := old.Choices[i]
					if c.ID != o.ID || c.Label != o.Label || c.AcceptsText != nil && *c.AcceptsText {
						t.Fatal("legacy option changed or became a text reply")
					}
				}
				if tc.form && len(old.Choices) != len(options) {
					t.Fatal("legacy form should offer just the explicit picks")
				}
			}
			r, w, err := s.Admit(t.Context(), "phone", "pick", store.Answer{
				ConversationID: old.ConversationID, Generation: old.Generation, RunID: old.RunID,
				RequestID: old.ID, RequestRev: old.Rev, ChoiceID: pick, Legacy: true,
			}, store.Admission{})
			if err != nil {
				t.Fatal(err)
			}
			if tc.pick != "" {
				if r.State != "accepted" || w.EffectID == "" || w.ChoiceID != pick || w.RequestNative != it.ID {
					t.Fatalf("legacy pick did not reach the intended request: %s/%s", r.State, r.Reason)
				}
			} else if r.State != "refused" || r.Reason != "terminal_only" || w.EffectID != "" {
				t.Fatalf("legacy partial answer: %s/%s", r.State, r.Reason)
			}
		})
	}
}

func legacyAdapterStore(t *testing.T, adapter string, it harness.Item) *store.Store {
	t.Helper()
	s := openStore(t, t.TempDir())
	t.Cleanup(func() { s.Close() })
	if _, err := s.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	c := newConv("c", "s", "chat", "file")
	c.named, c.gen, c.agent = true, "g", adapter
	if adapter == "opencode2" {
		c.agent = "opencode"
	}
	state := &sessionState{id: "s", desc: harness.Descriptor{
		Adapter: &harness.AdapterInfo{ID: adapter}, Capabilities: []string{harness.CapNeedsQuestions},
	}}
	term := &Terminal{opt: Options{Logf: t.Logf}, sessions: map[string]*sessionState{"s": state}}
	c.apply(engine.Published{Items: []harness.Item{it}}, nil, 100, t.Logf)
	term.keepOpen(c, state, engine.WaitingRequest{ID: it.ID, Item: it, FormAdapter: adapter})
	reading, _ := c.reading(10, store.ConversationUpdate{SessionID: "s", ProjectID: "p", Title: "Shop",
		Agent: c.agent, Route: "terminal", Generation: c.gen, Availability: "online", Actions: term.offersOf(c)}, false)
	if err := s.RecordReading(t.Context(), reading); err != nil {
		t.Fatal(err)
	}
	return s
}

func legacyAdapterSnapshot(t *testing.T, s *store.Store, forms, live bool) *workspace.Request {
	t.Helper()
	p, err := s.Snapshot(t.Context(), store.SnapshotRequest{Forms: forms, Recent: 1})
	if err != nil {
		t.Fatal(err)
	}
	var ask *workspace.Request
	var chat *workspace.Conversation
	for _, item := range decode(t, p.Items) {
		switch v := item.(type) {
		case *workspace.Request:
			ask = v
		case *workspace.Conversation:
			chat = v
		}
	}
	mode := "terminal"
	if live {
		mode = "live"
	}
	if ask == nil || chat == nil || ask.State != "open" || ask.ResponseMode != mode ||
		slices.Contains(chat.Actions, "answer") != live {
		t.Fatalf("forms=%t: expected live=%t on both request and conversation", forms, live)
	}
	return ask
}
