package approval

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A dialog that shows more of a command than the row read opens a request
// that says so: the apps offer no approval for one with bytes missing.
func TestACutScreenTargetOpensAsCut(t *testing.T) {
	raw, err := os.ReadFile("../detect/testdata/cline/real-permission-command.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, more string
		cut        bool
	}{{"recorded", "", false}, {"second row", "   rm -rf build\n", true}} {
		t.Run(tc.name, func(t *testing.T) {
			screen := strings.Replace(string(raw), "   $ touch x.txt\n", "   $ touch x.txt\n"+tc.more, 1)
			p, ok := detect.Detect(screen)
			if !ok {
				t.Fatal("no prompt")
			}
			st, _ := newStore(t, &fakeTmux{screen: screen})
			st.PromptSeen(context.Background(), sess, p)
			a := st.Pending(sess)[0]
			i := a.Inspection
			if i == nil || i.Source != wire.SourceScreen || i.Text != "touch x.txt" || (i.OmittedBytes > 0) != tc.cut {
				t.Fatalf("inspection %+v", i)
			}
			if a.Detail == nil || strings.Contains(*a.Detail, "bytes missing") != tc.cut {
				t.Fatalf("detail %v", a.Detail)
			}
		})
	}
}
