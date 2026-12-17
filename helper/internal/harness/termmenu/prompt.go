package termmenu

import (
	"regexp"
	"strings"
	"unicode/utf8"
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
	// where the field is. Spaces before a drawn cursor are kept; without
	// one, trailing spaces cannot be told from the empty field and are
	// left out. It is read to tell an empty field from one someone has
	// typed into and to compare with an entry; it is never shown.
	Text string
	// Width is how many terminal cells of text the field shows at most:
	// from where its text begins to the box's right edge, less the cell
	// the cursor takes after the text and the box's inner margin. A
	// longer text scrolls and shows only its end. Zero where the field's
	// edge is not seen.
	Width int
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
				p.Text, p.Width = fieldText(lines[i], strings.IndexAny, ">❯", lines[top])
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
				p.Text, p.Width = fieldText(lines[i], strings.Index, ":", lines[top])
				p.Empty = content == ""
				p.Secure = !p.Empty && maskedContent.MatchString(content)
				// A drawn cursor works as after a mark: the field is empty
				// only if it stands right after the label.
				if at, ok := drawnIn(lines[i]); ok {
					p.Focused = true
					before := strings.TrimLeft(strings.TrimLeft(text(lines[i][:at]), " "), rules)
					before = strings.TrimPrefix(before, " ")
					p.Empty = p.Empty && (before == g[1]+": " || before == g[1]+":")
				}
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

// fieldText reads a field's text from its line, from the cell after the
// mark or label (and the one space after it) to the box's right edge,
// and how many cells of text the field shows. find locates the mark or
// the label's colon in the line's text. top is the box's top edge, whose
// corner gives the right edge where the line draws none.
func fieldText(line []cell, find func(string, string) int, mark string, top []cell) (string, int) {
	s := text(line)
	at := find(s, mark)
	if at < 0 {
		return "", 0
	}
	// One cell per character: the mark's cell is its place in the text.
	start := utf8.RuneCountInString(s[:at]) + 1
	if start < len(line) && line[start].r == ' ' && !line[start].rev {
		start++
	}
	end := len(line)
	for i := len(line) - 1; i >= start; i-- {
		if strings.ContainsRune(rules, line[i].r) {
			end = i
			break
		}
	}
	right := -1
	if end < len(line) {
		right = columns(line[:end])
	} else {
		for i := len(top) - 1; i >= 0; i-- {
			if top[i].r == '╮' || top[i].r == '┐' {
				right = columns(top[:i])
				break
			}
		}
	}
	width := 0
	if right >= 0 {
		width = max(right-columns(line[:min(start, len(line))])-2, 0)
	}
	if start >= end {
		return "", width
	}
	field := line[start:end]
	// A drawn cursor with nothing after it ends the text: the spaces
	// before it are the entry's own.
	if c, ok := drawnIn(field); ok && field[c].r == ' ' && strings.TrimSpace(text(field[c+1:])) == "" {
		return text(field[:c]), width
	}
	return strings.TrimRight(text(field), " "), width
}

// columns counts the terminal cells a run of cells takes on the screen.
func columns(cells []cell) int {
	n := 0
	for _, c := range cells {
		n += RuneWidth(c.r)
	}
	return n
}

// Width counts the terminal cells a text takes, a wide character as two.
func Width(s string) int {
	n := 0
	for _, r := range s {
		n += RuneWidth(r)
	}
	return n
}

// RuneWidth is the number of terminal cells a character takes: two for
// the wide characters of East Asian scripts and emoji, one otherwise.
func RuneWidth(r rune) int {
	if r >= 0x1100 && (r <= 0x115f || r >= 0x2e80 && r <= 0xa4cf || r >= 0xac00 && r <= 0xd7a3 ||
		r >= 0xf900 && r <= 0xfaff || r >= 0xfe30 && r <= 0xfe4f || r >= 0xff00 && r <= 0xff60 ||
		r >= 0xffe0 && r <= 0xffe6 || r >= 0x1f300 && r <= 0x1faff || r >= 0x20000) {
		return 2
	}
	return 1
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
