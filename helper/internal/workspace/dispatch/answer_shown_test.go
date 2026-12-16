package dispatch

import (
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
)

// asShown is q asking what the rig's request q1 shows the person.
func asShown(q engine.Question) engine.Question {
	q.Prompt = "Run the tests?"
	q.Options = []harness.Choice{{ID: "once", Label: "Once"}, {ID: "deny", Label: "Deny"}}
	q.AllowText = true
	q.Count, q.Answerable = 1, true
	return q
}

// withForm is q as a form of count questions.
func withForm(q engine.Question, count int, multi, answerable bool) engine.Question {
	q.Count, q.Multi, q.Answerable = count, multi, answerable
	return q
}

// askedWhen is q asked at at.
func askedWhen(q engine.Question, at time.Time) engine.Question {
	q.At = at
	return q
}
