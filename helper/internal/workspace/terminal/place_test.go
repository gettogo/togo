package terminal

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A shell command of OMP's comes with where it runs, for every client that
// can show it, and is still answered in the terminal by all of them: the
// workspace shows no place yet. Opening that is a change of its own, and
// this test is what it changes.
func TestAnOMPCommandStaysInTheTerminalThoughItsPlaceIsKnown(t *testing.T) {
	const screen = "╭─ Allow tool: bash ───────╮\n│ Command: make            │\n│ ❯ Approve                │\n│   Approve bash for this session │\n│   Deny                   │\n" +
		"├──────────────────────────┤\n│ ↑/↓ choose · ⏎ select    │\n╰──────────────────────────╯\n"
	if c, shown := detect.OMPCommand(screen); shown != detect.ShownWhole || c != "make" {
		t.Fatalf("%q %v", c, shown)
	}
	for name, call := range map[string]wire.ShellCall{
		"its own folder": {Command: "make", Folder: "/w"},
		"another":        {Command: "make", Folder: "/w", Cwd: "/etc", Env: []wire.CallVar{{Name: "A", Value: "1"}}},
	} {
		place := inspection.PlaceOf(call)
		a := wire.Approval{RequestID: "r", Agent: "omp", Source: wire.SourceScreen, Title: "Allow tool: bash", Snippet: screen, Command: "make",
			Options:    []wire.Option{{N: 1, Label: "Approve", Role: wire.RoleApprove}, {N: 3, Label: "Deny", Role: wire.RoleDeny}},
			Inspection: &wire.Inspection{Kind: wire.SubjectCommand, Text: "make", Source: wire.SourceDialog, Place: place, Elsewhere: inspection.Elsewhere(call)}}
		if why, lasting := TypedOffer(a); why != typedOMPPlace || !lasting {
			t.Errorf("%s: offered here: %q %v", name, why, lasting)
		}
		u := askedBy(a, "/w")
		if u.Action.Place != place || u.Action.Elsewhere != a.Inspection.Elsewhere {
			t.Errorf("%s: the request says %+v", name, u.Action)
		}
		if o := openOf(t, a); o.ResponseMode != terminalOnly {
			t.Errorf("%s: mode %s", name, o.ResponseMode)
		}
	}
}

// A command its dialog left rows of out is cut by an unknown amount on the
// request too, not by the one byte that marks it.
func TestARequestSaysThatItsCutIsUnknown(t *testing.T) {
	a := wire.Approval{Inspection: &wire.Inspection{Kind: wire.SubjectCommand, Text: "make one", Source: wire.SourceScreen, OmittedBytes: 1, OmittedUnknown: true}}
	if u := askedBy(a, "/w"); !u.Action.OmittedUnknown || u.Action.OmittedBytes != 1 || u.Action.Whole() {
		t.Errorf("%+v", u.Action)
	}
	a.Inspection.OmittedBytes, a.Inspection.OmittedUnknown = 30, false
	if u := askedBy(a, "/w"); u.Action.OmittedUnknown || u.Action.OmittedBytes != 30 {
		t.Errorf("%+v", u.Action)
	}
}
