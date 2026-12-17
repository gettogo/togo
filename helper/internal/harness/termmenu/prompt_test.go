package termmenu

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The line OMP 19.7 draws for a path longer than its field: the path's
// last 69 characters, the cursor, the margin and the edge.
const ompLongPath = "│\x1b[39m \x1b[38;2;141;148;163mPath: \x1b[39m" +
	"bcdefghijabcdefghijabcdefghijabcdefghijabcdefghijabcdefghijabcdefghij" +
	"\x1b[7m \x1b[0m \x1b[38;2;42;48;56m│"

func readTestdata(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// withField is a recorded screen with its field's line replaced.
func withField(screen, mark, line string) string {
	lines := strings.Split(screen, "\n")
	for i, l := range lines {
		if strings.Contains(l, mark) && strings.HasPrefix(l, "│") {
			lines[i] = line
		}
	}
	return strings.Join(lines, "\n")
}

// A field's width is what its box leaves for the text: from where the
// text begins to the right edge, less the cursor's cell and the margin.
// OMP 19.7 draws a path longer than its field as its last 69 characters
// in a field 69 cells wide.
func TestAFieldReportsItsWidth(t *testing.T) {
	cursor := readTestdata(t, "omp-move-prompt-cursor.ansi")
	for _, c := range []struct {
		name, screen string
		width, text  int
	}{
		{"marked box", readTestdata(t, "omp-prompt.ansi"), 73, 0},
		{"label box", readTestdata(t, "omp-move-prompt.ansi"), 35, 0},
		{"label box with a drawn cursor", cursor, 69, 0},
		{"label box, a long path", withField(cursor, "Path: ", ompLongPath), 69, 69},
	} {
		p, ok := ReadPrompt(c.screen)
		if !ok || p.Width != c.width || Width(p.Text) != c.text {
			t.Errorf("%s: read %v, width %d, text %d cells; want width %d, text %d cells",
				c.name, ok, p.Width, Width(p.Text), c.width, c.text)
		}
	}
}

// The field's text is read from where it begins: spaces before a drawn
// cursor are kept, wide characters take two cells and leave the width
// as it is, and a field without a right edge on its line takes it from
// the box's top corner.
func TestAFieldsTextIsReadCellByCell(t *testing.T) {
	box := readTestdata(t, "omp-prompt.ansi")
	field := func(text string, cells int, edge bool) string {
		line := "│\x1b[39m > " + text + "\x1b[7m \x1b[0m"
		if edge {
			line += strings.Repeat(" ", 79-4-cells-1) + "\x1b[38;2;42;48;56m│"
		}
		return line
	}
	for _, c := range []struct {
		name, text string
		cells      int
		edge       bool
	}{
		{"a trailing space", "ab ", 3, true},
		{"a leading space", " ab", 3, true},
		{"wide characters", "鍵鍵", 4, true},
		{"no right edge on the line", "ab", 2, false},
	} {
		p, ok := ReadPrompt(withField(box, "> \x1b[7m", field(c.text, c.cells, c.edge)))
		if !ok || p.Text != c.text || p.Width != 73 || p.Empty || !p.Focused {
			t.Errorf("%s: read %v, text %d cells, width %d, empty %v", c.name, ok, Width(p.Text), p.Width, p.Empty)
		}
	}
	// OMP 19.7 draws its cursor after the label too: the field is focused,
	// and empty only while the cursor stands right after the label.
	cursor := readTestdata(t, "omp-move-prompt-cursor.ansi")
	if p, ok := ReadPrompt(cursor); !ok || !p.Focused || !p.Empty || p.Label != "Path" {
		t.Errorf("label box with a drawn cursor: read %v, focused %v, empty %v", ok, p.Focused, p.Empty)
	}
	spaced := strings.Replace(cursor, "Path: \x1b[7m\x1b[39m \x1b[0m  ", "Path:   \x1b[7m\x1b[39m \x1b[0m", 1)
	if p, ok := ReadPrompt(spaced); !ok || p.Empty || p.Text != "  " {
		t.Errorf("label box holding spaces: read %v, empty %v, text %d cells", ok, p.Empty, Width(p.Text))
	}
	if Width("鍵a•") != 4 {
		t.Errorf("Width = %d, want 4", Width("鍵a•"))
	}
}
