package approval

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A request holds every row its dialog shows, and says so when the dialog
// may have left some out: the apps offer no approval for one with bytes missing.
func TestACutScreenTargetOpensAsCut(t *testing.T) {
	raw, err := os.ReadFile("../detect/testdata/vibe/real-permission-80.txt")
	if err != nil {
		t.Fatal(err)
	}
	const row = "│ touch x.txt                                                                  │\n"
	const more = "│ rm -rf build                                                                 │\n"
	for _, tc := range []struct {
		name, screen, text string
		cut                bool
	}{
		{"recorded", string(raw), "touch x.txt", false},
		{"second row", strings.Replace(string(raw), row, row+more, 1), "touch x.txt\nrm -rf build", false},
		{"full box", strings.Replace(string(raw), row, row+strings.Repeat(more, 20), 1), "touch x.txt" + strings.Repeat("\nrm -rf build", 20), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			screen := tc.screen
			p, ok := detect.Detect(screen)
			if !ok {
				t.Fatal("no prompt")
			}
			st, _ := newStore(t, &fakeTmux{screen: screen})
			st.PromptSeen(context.Background(), sess, p)
			a := st.Pending(sess)[0]
			i := a.Inspection
			if i == nil || i.Source != wire.SourceScreen || i.Text != tc.text || (i.OmittedBytes > 0) != tc.cut {
				t.Fatalf("inspection %+v", i)
			}
			// How much is cut is not known, so no number is given in words.
			if i.OmittedUnknown != tc.cut || tc.cut && i.OmittedBytes != 1 {
				t.Fatalf("inspection %+v", i)
			}
			if a.Detail == nil || strings.HasPrefix(*a.Detail, "Part of this command is not shown · ") != tc.cut || strings.Contains(*a.Detail, "byte") {
				t.Fatalf("detail %v", a.Detail)
			}
		})
	}
}

// The words over a cut target give a number only when it was counted.
func TestACutTargetSaysWhatIsKnown(t *testing.T) {
	for want, i := range map[string]wire.Inspection{
		"30 bytes missing":                  {Kind: wire.SubjectCommand, OmittedBytes: 30},
		"1 byte missing":                    {Kind: wire.SubjectCommand, OmittedBytes: 1},
		"Part of this command is not shown": {Kind: wire.SubjectCommand, OmittedBytes: 1, OmittedUnknown: true},
		"Part of this request is not shown": {Kind: wire.SubjectText, OmittedBytes: 1, OmittedUnknown: true},
	} {
		i.Text, i.Source = "make", wire.SourceScreen
		if got := legacyDetail(i); got != want+" · make\n"+wire.InspectionWarning {
			t.Errorf("%q, want %q", got, want)
		}
	}
	// A counted cut stays counted, and an older app reads either as cut.
	counted := screenTarget(wire.Subject{Kind: wire.SubjectCommand, Text: "make", Omitted: 30})
	unknown := screenTarget(wire.Subject{Kind: wire.SubjectCommand, Text: "make", Omitted: -1})
	if counted.OmittedBytes != 30 || counted.OmittedUnknown || unknown.OmittedBytes != 1 || !unknown.OmittedUnknown {
		t.Errorf("counted %+v, unknown %+v", counted, unknown)
	}
	if raw, _ := json.Marshal(counted); strings.Contains(string(raw), "omittedUnknown") {
		t.Errorf("a counted cut sends %s", raw)
	}
}
