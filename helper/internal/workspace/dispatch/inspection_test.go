package dispatch

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

func TestPermissionInspectionMustStillMatchTheWorkspaceRequest(t *testing.T) {
	i := &wire.Inspection{Kind: "command", Text: "echo one\n\necho second", Source: "hook"}
	q := engine.Question{Prompt: "Allow", Count: 1, Answerable: true, Inspection: i, Options: []harness.Choice{{ID: "y", Label: "Yes"}}}
	o := store.OpenRequest{Question: q.Prompt, Choices: []workspace.Choice{{ID: "y", Label: "Yes"}}, Action: terminal.QuestionAction(i, "/project/shop")}
	if o.Action.Kind != "question" || o.Action.SubjectKind != "command" || o.Action.Command != i.Text || !shownQuestion(q, o) {
		t.Fatal("intact question refused")
	}
	for _, other := range []*wire.Inspection{nil, {Kind: "command", Text: i.Text + " ", Source: "hook"}, {Kind: "command", Text: i.Text, Source: "screen"}, {Kind: "command", Text: i.Text, Source: "hook", Redacted: true}, {Kind: "command", Text: i.Text, Source: "hook", OmittedBytes: 5}} {
		q.Inspection = other
		if shownQuestion(q, o) {
			t.Fatal("stale permission accepted")
		}
	}
}
