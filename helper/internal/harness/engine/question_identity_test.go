package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/panelock"
)

type interruptedDialog struct {
	quietTmux
	screen string
	keys   int
}

func (d *interruptedDialog) CapturePane(context.Context, string) (string, error) {
	return d.screen, nil
}

func (d *interruptedDialog) SendKeys(context.Context, string, bool, ...string) error {
	d.keys++
	return errors.New("lost the reply after the first key")
}

// A new helper gets the same native item but a new link to its screen
// approval. Both the workspace's check and version 1 consult the mark.
func TestRestoredQuestionBlocksBothAnswerPaths(t *testing.T) {
	for _, tc := range []struct {
		name, fixture, builtin, prompt string
		labels                         []string
	}{
		{"claude", "claude/ask-single", "claude_ask", "Which color do you prefer?", []string{"Red", "Blue"}},
		{"list", "omp/real-ask-single", "screen_answer", "What should I work on next?", []string{"Bug fixes", "New feature", "Refactoring"}},
		// A form of this one question; its record says so by Required.
		{"form", "omp/v19/ask-open", "screen_answer", "Which color should the button be?", []string{"Red", "Green", "Blue"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			screen, err := os.ReadFile("../../detect/testdata/" + tc.fixture + ".txt")
			if err != nil {
				t.Fatal(err)
			}
			id := "s_restart_" + tc.name
			path := filepath.Join(t.TempDir(), "approvals.json")
			tm := &interruptedDialog{screen: string(screen)}
			item := func(at time.Time, link string, closed bool) harness.Item {
				it := question("toolu_9", at, closed)
				it.Question.RequestID = link
				q := &it.Question.Questions[0]
				q.Prompt, q.Options = tc.prompt, nil
				if tc.name == "form" {
					optional := false
					q.Required, q.AllowText = &optional, true
				}
				if link == "relinked" {
					q.Header = "New heading after update"
					q.Prompt += " (expanded)"
				}
				for i, label := range tc.labels {
					q.Options = append(q.Options, harness.Choice{ID: []string{"n", "y", "z"}[i], Label: label})
				}
				return it
			}
			start := func(link string) (*memoryRig, *approval.Store) {
				ap := approval.New(approval.Config{Tmux: tm, Pub: quietPub{}, Path: path})
				e, s := questionEngine(t, id, ap)
				claudeAnswering(s, tc.builtin)
				r := &memoryRig{id: id, target: "toolu_9", e: e, s: s}
				r.publish(item(asked, link, false))
				return r, ap
			}
			first, ap := start("initial")
			if res := first.answer(t); res.Reason != harness.ReasonDoubt || tm.keys != 1 {
				t.Fatalf("first answer: %+v, keys %d", res, tm.keys)
			}
			ap.Flush()
			first.e.Unload(id)

			second, restored := start("relinked")
			defer restored.Flush()
			ctx, unlock, err := panelock.AcquireAnswers(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			q, ok := second.e.QuestionAt(ctx, id, second.target)
			unlock()
			if !ok || !q.Open || q.Answered || !q.InDoubt {
				t.Fatal("workspace lost the earlier attempt")
			}
			if res := second.answer(t); res.Reason != harness.ReasonDoubt || tm.keys != 1 {
				t.Fatalf("version 1 after restart: %+v, keys %d", res, tm.keys)
			}

			second.publish(item(asked, "relinked", true))
			if restored.QuestionInDoubt(id, questionIdentity(item(asked, "", false))) {
				t.Fatal("recorded closure left the old question in doubt")
			}
			second.publish(item(asked.Add(time.Second), "next", false))
			if res := second.answer(t); res.Reason != harness.ReasonDoubt || tm.keys != 2 {
				t.Fatalf("new question: %+v, keys %d", res, tm.keys)
			}
		})
	}
}

func TestQuestionIdentityUsesOnlyTheItemAndItsRecordedTime(t *testing.T) {
	it := question("a", asked, false)
	updated := harness.Clone(it)
	updated.At = it.At.In(time.FixedZone("east", 3600))
	updated.Question.Questions[0].Prompt = "Changed after an update"
	if questionIdentity(it) != questionIdentity(updated) || printOf(it) == printOf(updated) {
		t.Fatal("an update must preserve the mark and invalidate the live pin")
	}
	updated.At = updated.At.Add(time.Nanosecond)
	if questionIdentity(it) == questionIdentity(updated) {
		t.Fatal("lost the time asked")
	}
	it.Question.UnrecordedTime, updated.Question.UnrecordedTime = true, true
	if questionIdentity(it) != questionIdentity(updated) {
		t.Fatal("used the read time")
	}
	updated.ID = "b"
	if questionIdentity(it) == questionIdentity(updated) {
		t.Fatal("lost the item id")
	}
}

// An answer held to a hook or a call never becomes keys.
func TestAScreenAnswerWithoutKeysTypesNothing(t *testing.T) {
	screen, err := os.ReadFile("../../detect/testdata/omp/real-ask-single.txt")
	if err != nil {
		t.Fatal(err)
	}
	tm := &interruptedDialog{screen: string(screen)}
	e, s := questionEngine(t, "s_withoutkeys", approval.New(approval.Config{Tmux: tm, Pub: quietPub{}}))
	claudeAnswering(s, "screen_answer")
	it := question("ask-1", asked, false)
	q := &it.Question.Questions[0]
	q.Prompt, q.Options = "What should I work on next?", []harness.Choice{{ID: "y", Label: "Bug fixes"}, {ID: "n", Label: "New feature"}, {ID: "z", Label: "Refactoring"}}
	e.log.Append("s_withoutkeys", []harness.Item{it})
	res, err := e.answerScreenQuestion(WithoutKeys(t.Context()), s, "ask-1", map[string][]string{"a": {"y"}})
	if err != nil || res.Result != harness.ResultFallback || tm.keys != 0 {
		t.Fatalf("%+v %v, keys %d", res, err, tm.keys)
	}
}

// A request linked to the question while its answer is typed leaves it the
// same question for the next key; another wording, or time, does not.
func TestALinkedRequestDoesNotStopAnAnswersKeys(t *testing.T) {
	it := question("a", asked, false)
	linked := harness.Clone(it)
	linked.Question.RequestID = "rq_1"
	if asksOf(it) != asksOf(linked) || linked.Question.RequestID != "rq_1" {
		t.Fatal("the link made it another question, or was lost")
	}
	other := harness.Clone(it)
	other.Question.Questions[0].Prompt = "Delete?"
	if asksOf(it) == asksOf(other) || asksOf(it) == asksOf(question("a", asked.Add(time.Second), false)) {
		t.Fatal("another question passed for the same")
	}
}
