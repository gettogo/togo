package generic

import (
	"errors"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// In a pane of 24 rows Cline draws one command and the first of two alike
// (detect/testdata/cline/real-long-short-80x24.txt, real-long-lines-2-80x24.txt),
// so the phone cannot allow either. It is told why and can still deny.
func TestClineInAShortPaneIsOnlyDenied(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"real-long-short-80x24", "real-long-lines-2-80x24", "real-permission-command", "real-permission-command-47col"} {
		lv := start(t, "cline")
		r := lv.r
		lv.idle()
		r.Term.Open(&enginetest.Dialog{Screen: r.Term.MustCapture("detect/testdata/cline/" + name + ".txt")})
		r.Look()
		p := r.WaitPending(1, 3*time.Second)[0]
		if p.Inspection == nil || !p.Inspection.OmittedUnknown {
			t.Errorf("%s: not shown as cut: %+v", name, p.Inspection)
		}
		var bad *session.InvalidParamsError
		if err := r.Answer(p.RequestID, wire.DecisionApprove); !errors.As(err, &bad) || bad.Msg != inspection.NotWhole {
			t.Errorf("%s: allowed with %v", name, err)
		}
		if r.Term.Dialog() == nil || len(r.Term.KeysSent()) != 0 {
			t.Errorf("%s: a refused answer reached the pane: %v", name, r.Term.KeysSent())
		}
		if err := r.Answer(p.RequestID, wire.DecisionDeny); err != nil || r.Term.Dialog() != nil {
			t.Errorf("%s: not denied: %v", name, err)
		}
	}
}
