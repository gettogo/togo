package engine

import (
	"strings"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/harness"
)

// unsentNotice begins the id of a notice that carries an unsent prompt.
const unsentNotice = "unsent-"

// textCutMarker ends a text that was cut at MaxItemText.
const textCutMarker = "\n\n[Text cut here. The terminal has the full text.]"

// clipItemText limits chat text to MaxItemText bytes and says so when it cuts.
func clipItemText(s string) string {
	if len(s) <= harness.MaxItemText {
		return s
	}
	return clipBytes(s, harness.MaxItemText-len(textCutMarker)) + textCutMarker
}

func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func tailBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	start := len(s) - n
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// clipNoticeItem limits a notice's text, already redacted. One that
// carries an unsent prompt is the only copy a chat shows of it, so it
// keeps as much as a prompt does. Nothing of that prompt is in the
// terminal, and the cut says no such thing.
func clipNoticeItem(id, text string) string {
	if !strings.HasPrefix(id, unsentNotice) {
		return clipRunes(text, 4*harness.MaxTitle)
	}
	if len(text) <= harness.MaxItemText {
		return text
	}
	return clipBytes(text, harness.MaxItemText-len("…")) + "…"
}
