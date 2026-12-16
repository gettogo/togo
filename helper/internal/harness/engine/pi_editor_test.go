package engine

import (
	"os"
	"strings"
	"testing"
)

// Pi 0.73.1 in an 80x24 tmux pane. Capture from the editor through
// the footer, keeping the warning above it for the notice case.
func TestPiEditorScreens(t *testing.T) {
	for _, name := range []string{"empty", "wrapped", "up", "both", "down", "badge", "notice"} {
		data, err := os.ReadFile("testdata/pi-editor/" + name + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		ed, ok := parsePiEditor(string(data))
		if !ok || ed.empty() != (name == "empty" || name == "notice") {
			t.Fatal(name)
		}
		if ed.matches(strings.TrimSpace(strings.Repeat("filler text ", 17))) != (name == "wrapped") {
			t.Fatal("paste ownership", name)
		}
		if ed.matches(strings.Join(ed.rows, "\n")) && (ed.scrolled || name == "badge") {
			t.Fatal("hidden text", name)
		}
	}
}

func TestPiEditorRequiresBothRules(t *testing.T) {
	rule := strings.Repeat("─", 40)
	for _, input := range []string{"─── ↑ nope more ──\na\n" + rule, "─── ↓ 5 more ──\na\n" + rule, rule + "\na\n─── ↑ 1 more ───", rule + "\ntext\nstatus"} {
		if _, ok := parsePiEditor(input + "\nproject\nmodel"); ok {
			t.Fatal(input)
		}
	}
	ed, ok := parsePiEditor(rule + "\nfirst\nsecond\n" + rule + "\nproject\nmodel")
	if !ok || !ed.matches("first\nsecond") || ed.matches("second") {
		t.Fatal(ed)
	}
}
