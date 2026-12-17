package push

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/wire"
)

func TestWholeDialogCommandKeepsQuickAnswers(t *testing.T) {
	for _, source := range []string{wire.SourceDialog, wire.SourceScreen, wire.SourceMissing} {
		i := wire.Inspection{Kind: wire.SubjectCommand, Source: source, Text: "echo hello"}
		a := inspectedOpen(i, i.Text).Payload.(wire.ApprovalOpenEvent).Approval
		var p wire.PushPlaintext
		approvalPlaintext(&p, a)
		if (len(p.Options) > 0) != (source == wire.SourceDialog) {
			t.Fatalf("wrong quick answer for %s", source)
		}
	}
}
