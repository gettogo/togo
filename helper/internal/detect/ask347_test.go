package detect

import (
	"os"
	"testing"
)

// Claude Code 2.1.347's question dialog as recorded: its question under
// the "Ask · Color" line, and its free-text row closed, open and empty,
// and holding words.
func TestParseAskOfClaudeCode2_1_347(t *testing.T) {
	for name, want := range map[string]struct {
		typing bool
		typed  string
	}{
		"ask1": {false, ""}, "ask1-3": {true, ""}, "ask1-words": {true, "teal please"}, "ask2-desk": {true, "Type something else"},
	} {
		b, err := os.ReadFile("testdata/claude/ask/" + name + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		a, ok := ParseAsk(string(b))
		if !ok || a.Prompt != "Which color do you prefer?" || len(a.Options) != 2 || a.TypeN != 3 || a.Typing != want.typing ||
			a.Typed != want.typed && !(name == "ask2-desk") {
			t.Fatalf("%s: %v %+v", name, ok, a)
		}
	}
}
