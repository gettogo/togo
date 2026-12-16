package dispatch

import (
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
)

// asShown is q asking what the rig's request q1 shows the person.
func asShown(q engine.Question) engine.Question {
	q.Prompt = "Run the tests?"
	q.Options = []harness.Choice{{ID: "once", Label: "Once"}, {ID: "deny", Label: "Deny"}}
	q.AllowText = true
	return q
}
