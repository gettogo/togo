package source

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// A replay says when the file holds older records than it replays: cut by
// count, cut by bytes, and not cut when all of it fits.
func TestReplaySaysWhenItIsCut(t *testing.T) {
	records := func(n int, pad string) []byte {
		b := []byte(`{"type":"session","id":"abc"}` + "\n")
		for i := 0; i < n; i++ {
			b = append(b, `{"type":"message","n":`+strconv.Itoa(i)+`,"pad":"`+pad+"\"}\n"...)
		}
		return b
	}
	for _, tc := range []struct {
		name string
		file []byte
		cut  bool
	}{
		{"all of it", records(50, ""), false},
		{"by count", records(MaxRecords+50, ""), true},
		{"by bytes", records(30, strings.Repeat("x", 400<<10)), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "session.jsonl")
			if err := os.WriteFile(path, tc.file, 0o600); err != nil {
				t.Fatal(err)
			}
			tl := &tail{path: path, name: "session", replay: true, header: "session"}
			var got []harness.Record
			if err := tl.poll(func(r harness.Record) { got = append(got, r) }); err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0].Replay == nil || got[0].Cut != tc.cut {
				t.Fatalf("%d deliveries, cut %v, want one replay cut %v", len(got), len(got) > 0 && got[0].Cut, tc.cut)
			}
		})
	}
}
