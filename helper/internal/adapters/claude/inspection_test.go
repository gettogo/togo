package claude

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPermissionKeepsTheInputBeforeCleaning(t *testing.T) {
	for _, command := range []string{">log\t  echo\u202eone\u200b\n\nsecond\nthird\nfourth", strings.Repeat("a", 256) + "\nsecond", strings.Repeat("a", 16383) + "界\nsecond"} {
		b, _ := json.Marshal(map[string]any{"tool_name": "Bash", "tool_input": map[string]string{"command": command}})
		ev, _, err := Map("PermissionRequest", b, nil)
		if err != nil {
			t.Fatal(err)
		}
		b, _ = json.Marshal(ev.Data)
		var data struct {
			Inspection struct {
				Kind, Source, Text string
				OmittedBytes       int
			}
		}
		if err := json.Unmarshal(b, &data); err != nil {
			t.Fatal(err)
		}
		got := data.Inspection
		want := command
		if len(command) > 16384 {
			want = command[:16383]
		}
		if got.Source != "hook" || got.Kind != "command" || got.Text != want || got.OmittedBytes != len(command)-len(want) {
			t.Fatalf("got %d bytes, %d omitted, expected %d of %d", len(got.Text), got.OmittedBytes, len(want), len(command))
		}
	}
}
