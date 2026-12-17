package session

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/wire"
)

// Fold badges, as the agents that fold a paste draw them at the end of the
// input's row: Pi 0.73.1 "[paste #N +L lines]" or "[paste #N C chars]",
// Claude Code 2.1.347 "[Pasted text #N +L lines]", OpenCode 2.2.5
// "[Pasted ~L lines]" and Mistral Vibe 3.1.0 "[Pasted C characters]". omp
// 19.7.1 draws "📄 #N" there and the count on the box it opens above the
// line: "╭── 📄 #N ──╮" down to "╰ +L lines ─╯" or "╰ C chars ╯". Pi and
// omp count the paste's rows or its characters, Claude Code its line
// breaks, OpenCode the rows left after trimming it; characters are
// JavaScript string units.
var (
	numberedBadge = regexp.MustCompile(`\[(paste|Pasted text) #[1-9][0-9]*([^\]]*)\]$`)
	tildeBadge    = regexp.MustCompile(`\[Pasted ~([0-9]+) lines\]$`)
	vibeBadge     = regexp.MustCompile(`\[Pasted ([0-9]+) characters\]$`)
	ompBadge      = regexp.MustCompile(`📄 #([1-9][0-9]*)$`)
	ompBoxTop     = regexp.MustCompile(`^╭─+ 📄 #([1-9][0-9]*) ─*╮$`)
	ompBoxEnd     = regexp.MustCompile(`^╰ (\+[0-9]+ lines|[0-9]+ chars) ─*╯$`)
)

// folded reports whether rows[i] ends with the badge this agent draws for
// a folded paste of the typed text, after nothing but the input's mark.
func (c *TypedCheck) folded(rows []string, i int) bool {
	row := rows[i]
	breaks := strings.Count(c.typed, "\n")
	at, fits := 0, false
	if m := numberedBadge.FindStringSubmatchIndex(row); m != nil {
		at = m[0]
		switch kind, count := row[m[2]:m[3]], row[m[4]:m[5]]; {
		case kind == "paste" && c.draws("pi"):
			fits = count == fmt.Sprintf(" +%d lines", breaks+1) || count == fmt.Sprintf(" %d chars", pasteUnits(c.typed))
		case kind == "Pasted text" && c.draws("claude"):
			fits = count == claudeBreaks(breaks)
		}
	} else if m := tildeBadge.FindStringSubmatchIndex(row); m != nil && c.draws("opencode", "opencode2", "kilo") {
		// JavaScript's trim, which the editor uses.
		trimmed := strings.TrimFunc(c.typed, func(r rune) bool { return r == '\ufeff' || r != '\u0085' && unicode.IsSpace(r) })
		at, fits = m[0], row[m[2]:m[3]] == fmt.Sprint(1+strings.Count(trimmed, "\n"))
	} else if m := vibeBadge.FindStringSubmatchIndex(row); m != nil && c.draws("vibe") {
		count := row[m[2]:m[3]]
		at, fits = m[0], count == fmt.Sprint(utf8.RuneCountInString(c.typed)) || count == fmt.Sprint(len(c.typed))
	} else if m := ompBadge.FindStringSubmatchIndex(row); m != nil && c.draws("omp") {
		count := ompBoxCount(rows[:i], row[m[2]:m[3]])
		at, fits = m[0], count == fmt.Sprintf("+%d lines", breaks+1) || count == fmt.Sprintf("%d chars", pasteUnits(c.typed))
	}
	return fits && c.marks(verifyRow(row[:at]), rows, i-1)
}

// draws reports whether the pane's agent is one of agents, whose sign is
// being read. A command the user named may be any of them.
func (c *TypedCheck) draws(agents ...string) bool {
	return c.agent == wire.AgentCustom || slices.Contains(agents, c.agent)
}

// ompBoxCount returns the count omp wrote on the box of paste number n,
// drawn above its input line, or "".
func ompBoxCount(above []string, n string) string {
	for j := len(above) - 1; j >= 0; j-- {
		if top := ompBoxTop.FindStringSubmatch(above[j]); top == nil || top[1] != n {
			continue
		}
		for _, row := range above[j+1:] {
			if end := ompBoxEnd.FindStringSubmatch(row); end != nil {
				return end[1]
			}
		}
		return ""
	}
	return ""
}

func claudeBreaks(breaks int) string {
	switch breaks {
	case 0:
		return ""
	case 1:
		return " +1 line"
	}
	return fmt.Sprintf(" +%d lines", breaks)
}

func pasteUnits(text string) int {
	n := 0
	for _, r := range text {
		n += utf16.RuneLen(r)
	}
	return n
}
