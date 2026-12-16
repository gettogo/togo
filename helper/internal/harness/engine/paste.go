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
}

// visiblePaste compares the whole input, allowing soft breaks between
// rows. tmux drops a space at a word wrap. A newline in the input must
// still occur where a row ended.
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
		if !more {
			return tail == ""
		}
		switch {
		case strings.HasPrefix(tail, "\n"):
			tail = tail[1:]
		case row == "" || tail == "":
			return false
		case strings.HasPrefix(tail, " ") && !strings.HasPrefix(rest, " "):
			tail = tail[1:]
		}
		body, text = rest, tail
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
		if breaks < 3 && pasteLength(text) <= 800 {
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
			break
		}
		trimmed := strings.TrimSpace(text)
		lines := 1 + strings.Count(trimmed, "\n")
		ok := (lines > 2 || pasteLength(trimmed) > 150) && body == fmt.Sprintf("[Pasted ~%d lines]", lines)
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
		if body, ok := s.claudeLine(ctx); ok {
			return pasteMatches("claude", body, text)
		}
	case s.openCode2():
		screen, err := s.e.cfg.Screen(ctx, s.id)
		_, empty, ok, body := openCodeInput(screen)
		if err != nil || !ok || empty {
			break
		}
		proof, ok := pasteMatches("opencode2", body, text)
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
		rows := strings.Split(screen, "\n")
		if err != nil || !shown || y < 0 || y+2 >= len(rows) || !strings.HasSuffix(rows[y], "┃  "+body) || !openCodeFooter.MatchString(strings.TrimSpace(rows[y+2])) {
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
			return pasteMatches("pi", strings.Join(ed.rows, "\n"), text)
		}
	}
	return pasteProof{}, false
}
