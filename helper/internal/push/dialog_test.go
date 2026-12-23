package push

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/inspection"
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

// A notification shows the command alone. The app can also show the
// partially masked folder, even when it is the session's own folder.
func TestQuickAnswerNeedsAnUnmaskedSessionFolder(t *testing.T) {
	for _, folder := range []string{"/work/shop/app", "/work/[redacted]/app"} {
		call := wire.ShellCall{Command: "pwd", Folder: folder, Cwd: folder}
		i := inspection.New(wire.SubjectCommand, call.Command, wire.SourceDialog)
		i.Place, i.Elsewhere = inspection.PlaceOf(call), inspection.Elsewhere(call)
		masked := folder == "/work/[redacted]/app"
		if i.Elsewhere || i.PlaceCut || i.PlaceRedacted != masked {
			t.Fatalf("unexpected place for %q: %+v", folder, i.Place)
		}
		a := inspectedOpen(*i, i.Text).Payload.(wire.ApprovalOpenEvent).Approval
		var p wire.PushPlaintext
		approvalPlaintext(&p, a)
		if masked {
			if len(p.Options) != 0 || p.AllowText || p.Title != wire.InspectionWarning {
				t.Fatal("the notification offered an answer without showing the masked folder")
			}
		} else if len(p.Options) != len(a.Options) {
			t.Fatal("the same unmasked folder lost its quick answers")
		}
		if len(a.Options) != 3 || !inspection.MayAnswer(a.Inspection, false) || !inspection.MayAnswer(a.Inspection, true) {
			t.Fatal("the full request lost an answer")
		}
	}
}
