package terminal

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// A question item's record of its answer closes the request with the
// choice it names and what it decided, and with nothing it does not name.
func TestAQuestionClosureCarriesOnlyWhatItsRecordNames(t *testing.T) {
	one := func(allowText bool) []harness.Question {
		return []harness.Question{{ID: "0", Prompt: "Run it?", AllowText: allowText,
			Options: []harness.Choice{{ID: "once", Label: "Once"}, {ID: "always", Label: "Always"}, {ID: "reject", Label: "Reject"}}}}
	}
	permission := func(answered []string) *harness.QuestionBody {
		return &harness.QuestionBody{Questions: one(false), Answered: map[string][]string{"0": answered}, Approve: "once", Deny: "reject"}
	}
	decided := func(q *harness.QuestionBody, how string) *harness.QuestionBody { q.Decided = how; return q }
	withText := func(q *harness.QuestionBody) *harness.QuestionBody { q.Questions[0].AllowText = true; return q }
	for _, c := range []struct {
		name             string
		body             *harness.QuestionBody
		decision, choice string
	}{
		{"allowed once", permission([]string{"once"}), "allowed", "once"},
		{"another choice", permission([]string{"always"}), "answered", "always"},
		{"allowed always", decided(permission([]string{"always"}), harness.DecidedAllowed), "allowed", "always"},
		{"denied with a reason", decided(withText(permission([]string{"use make clean"})), harness.DecidedDenied), "denied", textChoice},
		{"denied with a reason that reads like a choice", decided(withText(permission([]string{"always"})), harness.DecidedDenied), "denied", ""},
		{"a reason alone", withText(permission([]string{"use make clean"})), "answered", textChoice},
		{"allowed, choice not named", decided(permission([]string{"later"}), harness.DecidedAllowed), "allowed", ""},
		{"denied", permission([]string{"reject"}), "denied", "reject"},
		{"no value", permission([]string{}), "", ""},
		{"two values", permission([]string{"once", "always"}), "", ""},
		{"not offered", permission([]string{"later"}), "", ""},
		{"a question", &harness.QuestionBody{Questions: one(false), Answered: map[string][]string{"0": {"always"}}}, "answered", "always"},
		{"typed", &harness.QuestionBody{Questions: one(true), Answered: map[string][]string{"0": {"only the unit tests"}}}, "answered", textChoice},
		{"several questions", &harness.QuestionBody{Questions: append(one(false), harness.Question{ID: "1", Prompt: "Where?"}),
			Answered: map[string][]string{"0": {"once"}, "1": {"here"}}}, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			it := harness.Item{ID: "per_1", TurnID: "t1", Kind: harness.KindQuestion, At: time.Unix(1, 0), Question: c.body}
			r, ok := questionRequest(it, "/home/shop")
			if !ok || len(r.updates) != 2 {
				t.Fatalf("updates %+v", r.updates)
			}
			closed := r.updates[1]
			if closed.State != "answered" || closed.Decision != c.decision || closed.ChoiceID != c.choice {
				t.Fatalf("closed %s, decision %q, choice %q; want %q, %q", closed.State, closed.Decision, closed.ChoiceID, c.decision, c.choice)
			}
		})
	}
}

// The same decision reaches the record through the engine's publishing:
// which choice allows and which denies is never sent to a client, and must
// survive the copy taken of what was published.
func TestAPublishedPermissionIsRecordedAsDecided(t *testing.T) {
	for choice, decision := range map[string]string{"once": "allowed", "reject": "denied"} {
		t.Run(decision, func(t *testing.T) {
			r := newRig(t, t.TempDir(), Options{})
			defer r.close()
			r.session("s1", "opencode", "/w", 10)
			ask := func(answered map[string][]string) engine.Published {
				return engine.Published{Session: "s1", Adapter: "opencode", Conversation: "n1", Named: true, Mapped: true,
					History: engine.HistoryComplete, Items: []harness.Item{
						{ID: "t1", TurnID: "t1", Kind: harness.KindTurn, At: t0, Turn: &harness.TurnBody{State: harness.StateRunning, Started: t0}},
						{ID: "per_1", TurnID: "t1", Kind: harness.KindQuestion, At: t0, Question: &harness.QuestionBody{
							Questions: []harness.Question{{ID: "0", Prompt: "Run it?", Options: []harness.Choice{{ID: "once", Label: "Once"}, {ID: "reject", Label: "Reject"}}}},
							Answered:  answered, Approve: "once", Deny: "reject"}}}}
			}
			r.term.Published(ask(nil))
			r.flush()
			from, err := r.st.Head(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			r.term.Published(ask(map[string][]string{"0": {choice}}))
			r.flush()
			ev, err := r.st.Follow(t.Context(), store.FollowRequest{After: from})
			if err != nil || ev == nil {
				t.Fatalf("nothing recorded: %v", err)
			}
			var q *workspace.Request
			for _, it := range decode(t, ev.Put) {
				if r, ok := it.(*workspace.Request); ok {
					q = r
				}
			}
			if q == nil || q.Outcome == nil || q.Outcome.Decision != decision || q.Outcome.ChoiceID != choice {
				t.Fatalf("recorded %+v, want %s by %s", q, decision, choice)
			}
		})
	}
}
