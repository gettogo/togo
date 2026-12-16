package termmenu

import (
	"regexp"
	"strings"
)

// Prompt is a panel that asks for one line of text: a title, an input line
// and the keys that submit or cancel it. Value is what the input line
// holds; it is read only to tell an empty field from one someone has typed
// into, and is never shown.
type Prompt struct {
	Title string
	// Label is the input line's own name where it has one ("Path:").
	Label string
	Hint  string
	Empty bool
	// Text is what the field draws: its text where the field shows what
	// is typed into it, mask glyphs where the field hides it, and empty
	// where the field is. It is read to tell an empty field from one
	// someone has typed into and to compare with an entry; it is never
	// shown.
	Text string
	// Focused: the harness draws its cursor in the input line. Row is the
	// screen row of that line, for a caller that knows where the
	// terminal's own cursor is.
	Focused bool
	Row     int
	// Pos is the field's place in the box: the rows below its top edge,
	// so two boxes with the same title and label can tell their fields
	// apart when the fields sit in different places.
	Pos int
	// Secure: the field hides the text typed into it, drawing mask glyphs
	// for it. An empty field shows nothing, so it is never secure.
	Secure bool
}

var (
	promptTop    = regexp.MustCompile(`^[╭┌]─+\s*([^─].*?)\s*─+[╮┐]$`)
	promptBottom = regexp.MustCompile(`^[╰└]─+[╯┘]$`)
	promptInput  = regexp.MustCompile(`^[>❯]\s?(.*)$`)
	// An input line named by a short label in place of a mark: "Path: ".
	promptLabel = regexp.MustCompile(`^([A-Z][A-Za-z ]{0,18}):(?:\s(.*))?$`)
	// A field's content drawn as mask glyphs: the field hides its text.
	maskedContent = regexp.MustCompile(`^[` + maskGlyphs + `]+$`)
)

// maskGlyphs is how an input field draws the text hidden in it, the marks
// detect's own input-line reader knows.
const maskGlyphs = "▪•*█"

// MaskCount counts the mask glyphs a field draws for the text hidden in
// it: one mark per character where the agent draws one mark per
// character.
func MaskCount(content string) int {
	n := 0
	for _, r := range content {
		if strings.ContainsRune(maskGlyphs, r) {
			n++
		}
	}
	return n
}

// ReadPrompt reads a text prompt from a screen: a titled box holding exactly
// one input line and a line of key hints, and no rows to choose from. A box
// with anything else in it is not read as one. Other text in the box is not
// kept: it may repeat what was entered.
func ReadPrompt(screen string) (Prompt, bool) {
	lines := parse(screen)
	// A list's box with no rows has a search line too; it is not a prompt.
	if _, empty := readEmptyList(lines); empty {
		return Prompt{}, false
	}
	for top := len(lines) - 1; top >= 0; top-- {
		g := promptTop.FindStringSubmatch(strings.TrimSpace(text(lines[top])))
		if g == nil {
			continue
		}
		p := Prompt{Title: strings.TrimSpace(g[1])}
		inputs, closed := 0, false
		help := 0
		for i := top + 1; i < len(lines) && i <= top+12; i++ {
			t := strings.TrimSpace(text(lines[i]))
			if promptBottom.MatchString(t) {
				closed = true
				break
			}
			t = strings.TrimSpace(strings.Trim(t, borders+rules))
			switch {
			case t == "":
			case promptInput.MatchString(t):
				inputs++
				p.Row, p.Pos = i, i-top
				content := strings.TrimSpace(promptInput.FindStringSubmatch(t)[1])
				p.Text = content
				p.Empty = content == ""
				p.Secure = !p.Empty && maskedContent.MatchString(content)
				// With a drawn cursor the field is empty only if the
				// cursor stands right after the mark: spaces typed at the
				// desk are text too.
				if at, ok := drawnIn(lines[i]); ok {
					p.Focused = true
					before := strings.TrimLeft(strings.TrimLeft(text(lines[i][:at]), " "), rules)
					before = strings.TrimPrefix(before, " ")
					p.Empty = p.Empty && (before == "> " || before == "❯ " || before == ">" || before == "❯")
				}
			case hintWords.MatchString(t):
				p.Hint = t
			case promptLabel.MatchString(t):
				g := promptLabel.FindStringSubmatch(t)
				inputs++
				p.Row, p.Pos, p.Label = i, i-top, g[1]
				content := strings.TrimSpace(g[2])
				p.Text = content
				p.Empty = content == ""
				p.Secure = !p.Empty && maskedContent.MatchString(content)
			default:
				help++
			}
		}
		if !closed || inputs != 1 || p.Hint == "" || p.Title == "" || help > 3 {
			return Prompt{}, false
		}
		return p, true
	}
	return Prompt{}, false
}

// drawnIn finds a single cell in reverse video in a line.
func drawnIn(line []cell) (int, bool) {
	at, n := -1, 0
	for i, c := range line {
		if c.rev && (i == 0 || !line[i-1].rev) && (i+1 >= len(line) || !line[i+1].rev) {
			at, n = i, n+1
		}
	}
	return at, n == 1
}
