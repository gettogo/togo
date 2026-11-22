package standin

import (
	"path/filepath"
	"strings"
)

const effortHint = "⇧⇥ to change thinking effort"

// Footer is the two rows at the bottom of omp's screen: a status bar and,
// under it, the input line "╰─ text", which the adapter's pattern reads. An
// empty line carries the effort hint at its right end, as omp draws it. Text
// longer than the row is cut to its tail, so what is typed last stays in view.
// Every row fits cols, so the footer never wraps.
func Footer(cols int, model, cwd, typed string, busy bool) []string {
	status := " π > ◑ " + model + " > " + filepath.Base(cwd) + " ▶"
	if busy {
		status += " ⠋ Working…"
	}
	status = clipHead(status, cols)
	var input string
	switch {
	case typed != "":
		input = "╰─ " + clipTail(strings.NewReplacer("\n", " ", "\r", " ").Replace(typed), cols-3)
	case cols >= 60:
		pad := cols - len([]rune("╰─")) - len([]rune(effortHint))
		input = "╰─" + strings.Repeat(" ", pad) + effortHint
	default:
		input = "╰─"
	}
	return []string{status, input}
}

func clipHead(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func clipTail(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}
