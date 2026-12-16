package detect

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// Claude Code 2.1.3xx draws the command of a permission dialog between two
// dashed rules as wide as the pane (testdata/claude/wrapped, recorded on
// 2.1.347 at widths 40 to 200). A command of one line and at most 80
// characters follows one space and wraps at the width less two; a longer
// one, or one with a newline, follows " │ " on every line and wraps at the
// width less four. A wrap moves the space before a word that does not fit
// to the start of the next line; a word longer than a line is broken where
// it starts. Trailing spaces never reach a capture.
//
// Its subject is read from the first of those lines only, so two commands
// that start alike look the same to the prompt's fingerprint. An answer
// typed from away is tied to the whole command instead: the agent's own
// record of the tool call names it, and the screen must be what that
// command draws and nothing another command could draw. Where a line
// break could stand for a newline, a space or nothing, or a space could be
// hidden at a line's end, and the commands this would give differ to the
// shell, the dialog is answered in the terminal.

// claudeGutterAfter is the longest one-line command drawn without " │ ".
const claudeGutterAfter = 80

// Shown is how far a screen shows a command.
type Shown int

const (
	// ShownNot: the screen draws something else, or could have been drawn
	// from another command as well.
	ShownNot Shown = iota
	// ShownUnread: the command is not on screen whole: no dialog, or its
	// top scrolled away.
	ShownUnread
	// ShownWhole: the screen shows this command and could show no other.
	ShownWhole
)

// ClaudeCommand says how far screen shows Claude Code's permission dialog
// for exactly command.
func ClaudeCommand(screen, command string) Shown {
	width, body, ok := claudeFence(screen)
	switch {
	case !ok:
		return ShownUnread
	case !drawable(command) || !slices.Equal(claudeRender(command, width), body):
		return ShownNot
	case !claudeOnly(command, width, body):
		return ShownNot
	}
	return ShownWhole
}

// claudeFence returns the width of the dialog's rules and the lines
// between them, when exactly two rules are on screen.
func claudeFence(screen string) (width int, body []string, ok bool) {
	width, _, body, ok = claudeFenced(screen)
	return width, body, ok
}

// claudeFenced is claudeFence with the lines above the first rule.
func claudeFenced(screen string) (width int, above, body []string, ok bool) {
	lines := window(screen)
	var rules []int
	for i, l := range lines {
		if isDashed(l) {
			rules = append(rules, i)
		}
	}
	if len(rules) != 2 || rules[1] == rules[0]+1 {
		return 0, nil, nil, false
	}
	return utf8.RuneCountInString(strings.TrimSpace(lines[rules[0]])), lines[:rules[0]], lines[rules[0]+1 : rules[1]], true
}

// drawable reports whether every character of command is one the model of
// the drawing knows: printable ASCII and newlines.
func drawable(command string) bool {
	if command == "" {
		return false
	}
	for i := 0; i < len(command); i++ {
		if c := command[i]; c != '\n' && (c < 0x20 || c > 0x7e) {
			return false
		}
	}
	return true
}

// claudeRender is what Claude Code draws for command at width, as a
// capture reads it.
func claudeRender(command string, width int) []string {
	prefix, cols := " ", width-2
	if strings.Contains(command, "\n") || len(command) > claudeGutterAfter {
		prefix, cols = " │ ", width-4
	}
	if cols < 1 {
		return nil
	}
	var out []string
	for _, line := range strings.Split(command, "\n") {
		for _, row := range wrapKeep(line, cols) {
			if r := strings.TrimRight(prefix+row, " "); strings.TrimSpace(r) != "" {
				out = append(out, r)
			}
		}
	}
	return out
}

// wrapKeep wraps line at cols the way the dialog does: each space goes
// with the word after it, and a word longer than a line is broken, on the
// current line unless starting it on the next saves a break.
func wrapKeep(line string, cols int) []string {
	rows := []string{""}
	for i, word := range strings.Split(line, " ") {
		piece := word
		if i > 0 {
			piece = " " + word
		}
		row := rows[len(rows)-1]
		switch {
		case len(row)+len(piece) <= cols:
			rows[len(rows)-1] += piece
		case len(piece) > cols:
			left := cols - len(row)
			if (len(piece)-1)/cols < 1+(len(piece)-left-1)/cols {
				rows, left = append(rows, ""), cols
			}
			rows[len(rows)-1] += piece[:left]
			for piece = piece[left:]; piece != ""; {
				n := min(cols, len(piece))
				rows, piece = append(rows, piece[:n]), piece[n:]
			}
		default:
			rows = append(rows, piece)
		}
	}
	return rows
}

// claudeOnly reports whether no command the shell reads differently from
// command draws body at width: each line break is read again as a
// newline, a space or nothing, and each line's end with hidden spaces.
func claudeOnly(command string, width int, body []string) bool {
	for _, alt := range claudeAlternatives(command, width) {
		if alt != command && !ShellSame(alt, command) && slices.Equal(claudeRender(alt, width), body) {
			return false
		}
	}
	return true
}

// claudeAlternatives are the commands that differ from command only where
// a capture cannot see it: at the start of each drawn line and at its end.
func claudeAlternatives(command string, width int) []string {
	var out []string
	add := func(at int, cut int, with string) {
		out = append(out, command[:at]+with+command[at+cut:])
	}
	spaces := func(at int) {
		for k := 1; k <= width; k++ {
			add(at, 0, strings.Repeat(" ", k))
		}
	}
	for _, at := range claudeBreaks(command, width) {
		switch {
		case at > 0 && command[at-1] == '\n':
			add(at-1, 1, "")
			add(at-1, 1, " ")
			spaces(at - 1)
		case at < len(command) && command[at] == ' ':
			add(at, 0, "\n")
			add(at, 1, "\n")
			add(at, 1, "")
			spaces(at)
		default:
			add(at, 0, "\n")
			add(at, 0, " ")
			spaces(at)
		}
	}
	spaces(len(command))
	add(len(command), 0, "\n")
	return out
}

// claudeBreaks are the places in command where a drawn line starts, other
// than the first.
func claudeBreaks(command string, width int) []int {
	cols := width - 2
	if strings.Contains(command, "\n") || len(command) > claudeGutterAfter {
		cols = width - 4
	}
	if cols < 1 {
		return nil
	}
	var out []int
	at := 0
	for i, line := range strings.Split(command, "\n") {
		if i > 0 {
			out = append(out, at)
		}
		pos := at
		for j, row := range wrapKeep(line, cols) {
			if j > 0 {
				out = append(out, pos)
			}
			pos += len(row)
		}
		at += len(line) + 1
	}
	return out
}

// ShellSame reports whether the shell reads a and b as the same words:
// they differ at most in spaces between words, outside quotes, escapes and
// heredocs, where every character counts.
func ShellSame(a, b string) bool {
	return slices.Equal(shellWords(a), shellWords(b))
}

// shellWords splits s into words and newlines the way a shell would before
// expanding anything. Quoted and escaped text is kept as written, and from
// a heredoc on everything is one word.
func shellWords(s string) []string {
	var out []string
	var cur strings.Builder
	word := false
	flush := func() {
		if word {
			out = append(out, cur.String())
			cur.Reset()
			word = false
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\':
			end := min(i+2, len(s))
			cur.WriteString(s[i:end])
			i, word = end-1, true
		case c == '\'' || c == '"':
			end := i + 1
			for end < len(s) && s[end] != c {
				if c == '"' && s[end] == '\\' {
					end++
				}
				end++
			}
			end = min(end+1, len(s))
			cur.WriteString(s[i:end])
			i, word = end-1, true
		case c == '<' && i+1 < len(s) && s[i+1] == '<':
			flush()
			return append(out, s[i:])
		case c == ' ' || c == '\t':
			flush()
		case c == '\n':
			flush()
			out = append(out, "\n")
		default:
			cur.WriteByte(c)
			word = true
		}
	}
	flush()
	return out
}
