package codex

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPermissionArgumentBoundariesAndMasking(t *testing.T) {
	for _, args := range [][]string{{"example", "a b", "", "c\nd"}, {"example", "--token", strings.Repeat("x", 25)}} {
		data, _ := json.Marshal(map[string]any{"tool_name": "exec_command", "tool_input": map[string]any{"command": args}})
		ev, err := (&Adapter{}).Map("PermissionRequest", strings.NewReader(string(data)), map[string]string{"TOGO_SESSION": "s_abc"})
		if err != nil {
			t.Fatal(err)
		}
		i := ev.Data.Inspection
		if i == nil {
			t.Fatal("no inspection")
		}
		if args[1] == "--token" {
			b, _ := json.Marshal(ev)
			if !i.Redacted || strings.Contains(string(b), args[2]) {
				t.Fatal("a private argument survived masking")
			}
		} else {
			want, _ := json.Marshal(args)
			if i.Redacted || i.Text != string(want) {
				t.Error("lost argument boundaries")
			}
		}
	}
}
