package detect

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Every recorded screen whose yes allows more than the prompt says, and no
// other: not a question, a command, or a folder to trust.
var unshownScreens = []string{
	"claude/edit-permission",
	"claude/plan-approval",
	"cline/real-permission-edit",
	"codex/patch-approval",
	"copilot/real-plan-review",
	"cursor/real-plan-ready",
	"cursor/real-plan-ready-47",
	"droid/real-permission-create-47",
	"droid/real-permission-create-80x24",
	"droid/real-spec-approval-47",
	"droid/real-spec-approval-80x24",
	"kimi/real-plan-review",
	"omp/tool-approval",
	"opencode/edit-permission",
}

func TestPromptsThatAskAboutMoreThanTheySay(t *testing.T) {
	files, _ := filepath.Glob("testdata/*/*.txt")
	var got []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if p, ok := Detect(string(b)); ok && p.Unshown {
			got = append(got, strings.TrimSuffix(strings.TrimPrefix(f, "testdata/"), ".txt"))
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, unshownScreens) {
		t.Errorf("marked %q", got)
	}
}
