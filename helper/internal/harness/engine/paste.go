package engine

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Pin the drawing as well as the text. A different arrangement of
// the same words could be an edit at the desk. Folded pastes keep
// their entire badge, including the paste number when one is drawn.
// Badges describe the paste, not its contents. Only the agent's record
// can prove which message it took.
type pasteProof struct {
	visible, badge string
	separator      bool
	column         int
}

// tmux omits trailing spaces on every row. Match all visible spaces
// exactly. At a soft break keep any indentation drawn on the next row.
func visiblePaste(body, text string) bool {
	if text == "" || body == "" {
		return false
	}
	for {
		row, rest, more := strings.Cut(body, "\n")
		tail, ok := strings.CutPrefix(text, row)
		if !ok {
			return false
		}
		trimmed := strings.TrimLeft(tail, " ")
		if !more {
			return trimmed == ""
		}
		if after, hard := strings.CutPrefix(trimmed, "\n"); hard {
			text = after
		} else {
			indent := len(rest) - len(strings.TrimLeft(rest, " "))
			missing := len(tail) - len(trimmed) - indent
			if missing < 0 || row == "" && missing == 0 || tail == "" {
				return false
			}
			text = tail[missing:]
		}
		body = rest
	}
}

// All three editors count JavaScript string units, including two for
// a character outside the basic multilingual plane.
func pasteLength(text string) int {
	n := 0
	for _, ch := range text {
		n += utf16.RuneLen(ch)
	}
	return n
}

var numberedPaste = regexp.MustCompile(`^\[(paste|Pasted text) #[1-9][0-9]*([^\]]*)\]$`)

var openCodeBadge = regexp.MustCompile(`^\[Pasted ~[0-9]+ lines\]$`)

// pasteMatches is shared by callers that can see the whole editor. It
// accepts only a complete, isolated badge that this paste could draw.
// Pi 0.73.1 counts rows, Claude Code 2.1.347 counts breaks, and
// OpenCode 2.2.5 counts rows after trimming the paste.
func pasteMatches(agent, body, text string) (pasteProof, bool) {
	if text == "" {
		return pasteProof{}, false
	}
	text = editorText(agent, text)
	breaks := strings.Count(text, "\n")
	m := numberedPaste.FindStringSubmatch(body)
	switch agent {
	case "pi":
		if m == nil || m[1] != "paste" {
			break
		}
		n := pasteLength(text)
		if breaks >= 10 {
			return pasteProof{badge: body}, m[2] == fmt.Sprintf(" +%d lines", breaks+1)
		}
		return pasteProof{badge: body}, n > 1000 && m[2] == fmt.Sprintf(" %d chars", n)
	case "claude":
		if m == nil || m[1] != "Pasted text" {
			break
		}
		if !claudeFolds(text) {
			return pasteProof{}, false
		}
		suffix := ""
		if breaks == 1 {
			suffix = " +1 line"
		} else if breaks > 1 {
			suffix = fmt.Sprintf(" +%d lines", breaks)
		}
		return pasteProof{badge: body}, m[2] == suffix
	case "opencode2":
		if !openCodeBadge.MatchString(body) {
			text = strings.ReplaceAll(text, "\t", "  ")
			break
		}
		trimmed, folded := openCodeFold(text)
		lines := 1 + strings.Count(trimmed, "\n")
		ok := folded && body == fmt.Sprintf("[Pasted ~%d lines]", lines)
		return pasteProof{badge: body, separator: true}, ok
	}
	// A literal spelling of a badge is indistinguishable from a real
	// folded paste. Only use visible text after ruling out a badge.
	return pasteProof{visible: body}, visiblePaste(body, text)
}

// readPaste takes its evidence from the input alone, never from a
// matching line in the conversation above it.
func (s *sess) readPaste(ctx context.Context, text string) (pasteProof, bool) {
	switch {
	case s.claudeCode():
		if body, last, ok := s.claudeRows(ctx); ok {
			return s.matchRows(ctx, "claude", body, text, last, 2)
		}
	case s.openCode2():
		screen, err := s.e.cfg.Screen(ctx, s.id)
		_, empty, ok, body, last := openCodeInput(screen)
		if err != nil || !ok || empty {
			break
		}
		rows := strings.Split(screen, "\n")
		start := strings.Index(rows[last], "┃") + 3
		proof, ok := s.matchRows(ctx, "opencode2", body, text, last, start)
		if !ok || !proof.separator {
			return proof, ok
		}
		// A folded paste leaves one space after its badge. Plain pane
		// captures strip trailing spaces. Check the cursor on that very
		// row, both before Backspace and once the space has gone.
		// OpenCode has no paste number. Two folded pastes with the
		// same line count and cursor are indistinguishable here.
		// Delivery still requires the exact message in its record.
		if s.e.cfg.Cursor == nil {
			break
		}
		x, y, shown, err := s.e.cfg.Cursor(ctx, s.id)
		if err != nil || !shown || y != last {
			break
		}
		switch x - utf8.RuneCountInString(rows[y]) {
		case 1:
			return proof, true
		case 0:
			proof.separator = false
			return proof, true
		}
	default:
		if ed, ok := s.piEditor(ctx); ok && !ed.scrolled {
			return s.matchRows(ctx, "pi", strings.Join(ed.rows, "\n"), text, ed.last, 0)
		}
	}
	return pasteProof{}, false
}

// A real cursor on the last input row distinguishes a missing space from
// one dropped by tmux. Pi and Claude hide the hardware cursor but park it
// at the insertion point. Some terminals leave it on the footer instead.
func (s *sess) matchRows(ctx context.Context, agent, body, text string, last, start int) (pasteProof, bool) {
	proof, ok := pasteMatches(agent, body, text)
	if !ok || proof.separator || s.e.cfg.Cursor == nil {
		return proof, ok
	}
	x, y, _, err := s.e.cfg.Cursor(ctx, s.id)
	if err != nil {
		return pasteProof{}, false
	}
	if y != last {
		return proof, true
	}
	proof.column = x + 1
	row := body[strings.LastIndexByte(body, '\n')+1:]
	n, known := cells(row)
	if !known {
		// A wide or combining character may use a different number of
		// cells. Pin the column but do not guess its width.
		return proof, true
	}
	spaces := 0
	if proof.badge == "" {
		drawn := editorText(agent, text)
		if agent == "opencode2" {
			drawn = strings.ReplaceAll(drawn, "\t", "  ")
		}
		spaces = len(drawn) - len(strings.TrimRight(drawn, " "))
	}
	return proof, x == start+n+spaces
}
