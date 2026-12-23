package approval

import (
	"context"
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
			if a.Detail == nil || strings.Contains(*a.Detail, "bytes missing") != tc.cut {
				t.Fatalf("detail %v", a.Detail)
			}
		})
	}
}
