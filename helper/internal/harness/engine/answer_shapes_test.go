package engine

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
)

func choices(ids ...string) []harness.Choice {
	out := make([]harness.Choice, 0, len(ids))
	for _, id := range ids {
		out = append(out, harness.Choice{ID: id, Label: id})
	}
	return out
}

// Who answered, for the record of each agent that can be answered from
// the phone, in the shape that agent really records it: the questions and
// the answers as the adapter's own test reads them from a recorded session
// (named per case). Agents echo option ids, labels, words, or nothing.
func TestWhoAnsweredByEachAgentsRecord(t *testing.T) {
	t.Parallel()
	color := harness.Question{ID: "q1", Prompt: "Which color do you prefer?", Options: []harness.Choice{
		{ID: "opt1", Label: "Red"}, {ID: "opt2", Label: "Blue"}}}
	perm := harness.Question{ID: "0", Header: "Permission", Options: []harness.Choice{
		{ID: "once", Label: "Allow once"}, {ID: "always", Label: "Always allow"}, {ID: "reject", Label: "Deny"}}}
	db := harness.Question{ID: "0", Prompt: "Which database should we use?", AllowText: true, Options: choices("Postgres", "SQLite", "MongoDB")}
	areas := harness.Question{ID: "0", Header: "Areas", Multi: true, AllowText: true, Options: choices("Backend", "Frontend", "Infra")}
	rollout := harness.Question{ID: "1", Header: "Rollout", AllowText: true, Options: choices("all at once", "staged by region")}
	focus := harness.Question{ID: "next_focus", Prompt: "What should I work on next?", Options: choices("Bug fixes", "New feature", "Refactoring")}
	level := harness.Question{ID: "level", AllowText: true, Options: choices("Info", "Debug")}
	// OpenCode 2's form (opencode/testdata/v2/forms.sse): the template
	// sends a boolean as true or false and a number as a JSON number, and
	// the record echoes what OpenCode stored (opencode/needs2.go).
	notify := harness.Question{ID: "notify!", Options: []harness.Choice{{ID: "true", Label: "Yes"}, {ID: "false", Label: "No"}}}
	retries := harness.Question{ID: "retries#", AllowText: true}
	name := harness.Question{ID: "name", AllowText: true}
	targets := harness.Question{ID: "targets[]", Multi: true, Options: choices("ios", "mac", "linux")}
	formColor := harness.Question{ID: "q0", Prompt: "Do you prefer red or blue?", AllowText: true, Options: choices("Red", "Blue")}

	type rec = map[string][]string
	cases := []struct {
		name      string
		qs        []harness.Question
		sent, got rec
		doubt     bool
		want      string
	}{
		// claude/questions_test.go TestReplayedQuestionComesBackAnswered: ids.
		{"claude ids", []harness.Question{color}, rec{"q1": {"opt2"}}, rec{"q1": {"opt2"}}, false, wire.ResolutionPhone},
		{"claude ids, the desk chose otherwise", []harness.Question{color}, rec{"q1": {"opt1"}}, rec{"q1": {"opt2"}}, false, wire.ResolutionDesk},
		{"claude label sent", []harness.Question{color}, rec{"q1": {"Blue"}}, rec{"q1": {"opt2"}}, false, wire.ResolutionPhone},
		// codex/questions.go resolved: every question with no value.
		{"codex nothing", []harness.Question{perm}, rec{"0": {"once"}}, rec{"0": {}}, false, wire.ResolutionPhone},
		{"codex nothing, in doubt", []harness.Question{perm}, rec{"0": {"once"}}, rec{"0": {}}, true, wire.ResolutionDesk},
		// opencode/events2_test.go TestRecordedSession2: the reply id.
		{"opencode permission id", []harness.Question{perm}, rec{"0": {"once"}}, rec{"0": {"once"}}, false, wire.ResolutionPhone},
		{"opencode permission rejected at the desk", []harness.Question{perm}, rec{"0": {"once"}}, rec{"0": {"reject"}}, false, wire.ResolutionDesk},
		{"opencode form label", []harness.Question{formColor}, rec{"q0": {"Blue"}}, rec{"q0": {"Blue"}}, false, wire.ResolutionPhone},
		{"opencode 2 number", []harness.Question{retries}, rec{"retries#": {"2.50"}}, rec{"retries#": {"2.5"}}, false, wire.ResolutionPhone},
		{"opencode 2 integer", []harness.Question{retries}, rec{"retries#": {"3"}}, rec{"retries#": {"3"}}, true, wire.ResolutionPhone},
		{"opencode 2 number differs", []harness.Question{retries}, rec{"retries#": {"2.50"}}, rec{"retries#": {"25"}}, false, wire.ResolutionDesk},
		{"opencode 2 boolean", []harness.Question{notify}, rec{"notify!": {"false"}}, rec{"notify!": {"false"}}, true, wire.ResolutionPhone},
		{"opencode 2 boolean by label", []harness.Question{notify}, rec{"notify!": {"No"}}, rec{"notify!": {"false"}}, true, wire.ResolutionPhone},
		{"opencode 2 words with space", []harness.Question{name}, rec{"name": {"togo "}}, rec{"name": {"togo"}}, true, wire.ResolutionPhone},
		{"opencode 2 words are not numbers", []harness.Question{name}, rec{"name": {"2.50"}}, rec{"name": {"2.5"}}, false, wire.ResolutionDesk},
		{"opencode 2 several in another order", []harness.Question{targets}, rec{"targets[]": {"mac", "ios"}}, rec{"targets[]": {"ios", "mac"}}, true, wire.ResolutionPhone},
		// omp/ask.go askAnswers, selectedOptions as omp records them.
		{"omp label", []harness.Question{focus}, rec{"next_focus": {"New feature"}}, rec{"next_focus": {"New feature"}}, true, wire.ResolutionPhone},
		// cline, droid, crush, kimi, goose: the label, which is the id
		// (cline/ask_test.go, droid/real_session_test.go, crush/question_test.go,
		// kimi/interact_test.go, goose/question_test.go).
		{"label as id", []harness.Question{db}, rec{"0": {"SQLite"}}, rec{"0": {"SQLite"}}, true, wire.ResolutionPhone},
		{"label as id, dismissed", []harness.Question{db}, rec{"0": {"SQLite"}}, rec{"0": {}}, true, wire.ResolutionDesk},
		// vibe/ask_test.go TestAskUserQuestion: labels and words in one form.
		{"vibe labels and words", []harness.Question{areas, rollout}, rec{"0": {"Frontend", "Backend"}, "1": {"staged by region"}},
			rec{"0": {"Backend", "Frontend"}, "1": {"staged by region"}}, true, wire.ResolutionPhone},
		{"vibe one of two differs", []harness.Question{areas, rollout}, rec{"0": {"Backend"}, "1": {"staged by region"}},
			rec{"0": {"Backend"}, "1": {"all at once"}}, false, wire.ResolutionDesk},
		{"vibe one echoed, one not", []harness.Question{areas, rollout}, rec{"0": {"Backend"}, "1": {"staged by region"}},
			rec{"0": {"Backend"}, "1": {}}, true, wire.ResolutionPhone},
		// copilot/ask_test.go TestAskOneOf: words typed for an option list.
		{"copilot words", []harness.Question{level}, rec{"level": {"trace please"}}, rec{"level": {"trace please"}}, true, wire.ResolutionPhone},
	}
	for _, c := range cases {
		body := harness.QuestionBody{Questions: c.qs, Answered: c.got}
		p := &phoneAnswer{sent: c.sent, delivered: true, doubt: c.doubt, record: &body}
		if got := p.verdict(); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
