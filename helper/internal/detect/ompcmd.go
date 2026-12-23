package detect

import "strings"

// OMP 19.7 asks before a shell command with a box titled "Allow tool:
// bash" whose first line is "Command: " and the command, on one line
// (testdata/omp/v19, recorded against a loopback stand-in for the
// model). A command too long for the box, or with a newline, is cut there
// and ends in "…"; one that fits is drawn as it is, every space kept. The
// box pads the line with spaces, so spaces at the command's end cannot be
// seen.
//
// No hook names OMP's command to the helper, so the screen alone has to
// say all of it: only a command drawn whole, ending where the shell would
// read the same words with or without spaces after it, is taken.

// ompBashTitle is the title of OMP's box for a shell command.
const ompBashTitle = "Allow tool: bash"

// OMPShell reports OMP's dialog for a shell command on screen, whole or
// cut: no other agent draws a box with that title.
func OMPShell(screen string) bool { return ompShellAt(window(screen)) >= 0 }

// ompShellAt is the line of the dialog's title, the lowest one, or -1.
func ompShellAt(lines []string) int {
	at := -1
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "╭─ "+ompBashTitle+" ") {
			at = i
		}
	}
	return at
}

// OMPCommand returns the command OMP's dialog on screen asks about, and
// how far the screen shows it.
func OMPCommand(screen string) (string, Shown) {
	lines := window(screen)
	at := ompShellAt(lines)
	if at < 0 || at+2 >= len(lines) {
		return "", ShownUnread
	}
	inner, ok := boxInner(lines[at+1])
	command, found := strings.CutPrefix(inner, "Command: ")
	next, _ := boxInner(lines[at+2])
	switch {
	case !ok || !found || !strings.HasPrefix(strings.TrimSpace(next), "❯ ") && !strings.HasPrefix(next, "  "):
		return "", ShownUnread
	case strings.HasSuffix(command, "…"), !drawable(command), strings.Contains(command, "\n"):
		return "", ShownNot
	case !ShellSame(command, command+" "):
		// Its end is inside quotes or a heredoc, where spaces the box
		// hides would count.
		return "", ShownNot
	}
	return command, ShownWhole
}

// boxInner is what a boxed line holds between "│ " and its right edge,
// without the padding.
func boxInner(l string) (string, bool) {
	t := strings.TrimSpace(l)
	inner, ok := strings.CutPrefix(t, "│ ")
	if !ok || !strings.HasSuffix(inner, "│") {
		return "", false
	}
	return strings.TrimRight(strings.TrimSuffix(inner, "│"), " "), true
}
