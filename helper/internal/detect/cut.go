package detect

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/gettogo/togo/helper/internal/wire"
)

// Cline, Crush, Cursor CLI and Mistral Vibe draw the command they ask
// about over as many rows as it takes, and a request's target is its first
// row. Every other row, and a first row the pane may have cut, is counted
// in Subject.Omitted, so the request never reads as the whole command.
// No recording shows how these dialogs break a long command, so rows are
// not joined: a wrap and a new line look the same.

// shownRow is one row of what a dialog asks about.
type shownRow struct {
	text string
	// room is the blank cells between its end and the edge it is cut at.
	room int
}

// edgeRoom is the most blank cells a cut row leaves: a dialog's padding,
// and one more where a double-width character did not fit.
const edgeRoom = 3

// cutDots matches a row that ends in the dots of a cut, with or without
// the folder Cursor adds, but not Go's "./...".
var cutDots = regexp.MustCompile(`(^|[^/])\.\.\.( in \S+)?$`)

// shownSubject is the subject of a dialog that draws rows of what it asks
// about: its first row, and how much of the rest is left out. known is
// false when rows may be missing that are not on screen. With no row to
// read the subject is the dialog's title, marked as cut.
func shownSubject(kind, title string, rows []shownRow, known bool) *wire.Subject {
	var s *wire.Subject
	if len(rows) > 0 {
		s = NewSubject(kind, rows[0].text)
	}
	if s == nil {
		if s = NewSubject(wire.SubjectText, title); s != nil {
			s.Omitted = max(1, s.Omitted)
		}
		return s
	}
	for _, r := range rows[1:] {
		s.Omitted += len("\n") + len(r.text)
	}
	first := rows[0]
	if !known || first.room <= edgeRoom || strings.Contains(first.text, "…") || cutDots.MatchString(first.text) ||
		s.Omitted == 0 && s.Text != normalise(first.text) { // cleaning took a character out
		s.Omitted = max(1, s.Omitted)
	}
	return s
}

// drawnRows is rows as Prompt.region keeps them.
func drawnRows(rows []shownRow) string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.text
	}
	return strings.Join(out, "\n")
}

// cells is how many columns a terminal gives s.
func cells(s string) int {
	n := 0
	for _, r := range s {
		n += runeCells(r)
	}
	return n
}

func runeCells(r rune) int {
	switch {
	case unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf):
		return 0
	case unicode.In(r, unicode.Han, unicode.Hangul, unicode.Hiragana, unicode.Katakana),
		r >= 0x3000 && r <= 0x303E, r >= 0xFF01 && r <= 0xFF60, r >= 0x1F300 && r <= 0x1FAFF:
		return 2
	}
	return 1
}

// cellAt is the byte index in s of the character at column col, -1 when
// none starts there.
func cellAt(s string, col int) int {
	at := 0
	for i, r := range s {
		if at == col {
			return i
		}
		if at += runeCells(r); at > col {
			break
		}
	}
	return -1
}

// endRoom is the blank cells at the end of a boxed row, before its edge.
func endRoom(raw string) int {
	inner := strings.TrimRight(strings.TrimRight(raw, " "), boxEdges)
	return cells(inner) - cells(strings.TrimRight(inner, " "))
}

// clineIndent is less than the indentation of a permission's preview, so a
// line of a command is not taken for the dialog's heading.
const clineIndent = 3

func indent(l string) int { return len(l) - len(strings.TrimLeft(l, " ")) }

// clinePermission reads Cline's tool approval; y approves, n denies.
func clinePermission(raw, lines []string) (Prompt, bool) {
	n := len(lines)
	btn := -1
	for i := n - 1; i >= 0 && i >= n-6; i-- {
		if clineButtons.MatchString(lines[i]) {
			btn = i
			break
		}
	}
	if btn < 0 {
		return Prompt{}, false
	}
	head := -1
	for i := btn - 1; i >= 0 && i >= btn-20; i-- {
		if strings.TrimSpace(lines[i]) == "Cline needs permission" && indent(raw[i]) < clineIndent {
			head = i
			break
		}
	}
	if head < 0 || head+1 >= btn {
		return Prompt{}, false
	}
	p := Prompt{Kind: KindPermission, Title: strings.TrimSpace(lines[head+1]),
		Options: []wire.Option{{N: 1, Label: "Approve", Role: wire.RoleApprove}, {N: 2, Label: "Deny", Role: wire.RoleDeny}},
		Keys:    map[int][]string{1: {"y"}, 2: {"n"}}}
	tool := ""
	if head+2 < btn {
		tool = strings.TrimSpace(lines[head+2])
	}
	// The preview has no edge of its own: the widest row on screen stands
	// for the pane's.
	width := 0
	for _, l := range raw {
		width = max(width, cells(l))
	}
	var rows []shownRow
	for i := min(head+3, btn); i < btn; i++ {
		if t := strings.TrimSpace(raw[i]); t != "" {
			rows = append(rows, shownRow{t, width - cells(raw[i])})
		}
	}
	kind, known := SubjectKindForTool(tool), true
	if len(rows) > 0 {
		if c, ok := strings.CutPrefix(rows[0].text, "$ "); ok {
			kind, rows[0].text = wire.SubjectCommand, c
		}
	}
	p.Subject, p.region = shownSubject(kind, p.Title, rows, known), drawnRows(rows)
	return p, true
}

// cursorRule is the rule over Cursor's dialog. It starts at the pane's
// edge, where no row of the command does.
var cursorRule = regexp.MustCompile(`^─{10,}$`)

// cursorSubject is the command over the question at line title: the rows
// from the dialog's rule, the first after a "$".
func cursorSubject(raw []string, title int) (*wire.Subject, string) {
	rule := -1
	for i := title - 1; i >= 0 && rule < 0; i-- {
		if cursorRule.MatchString(raw[i]) {
			rule = i
		}
	}
	name := strings.TrimSpace(raw[title])
	if rule < 0 {
		// The top of the dialog is not on screen, or its rule is not.
		return shownSubject(wire.SubjectText, name, nil, false), strings.Join(raw[:title], "\n")
	}
	var rows []shownRow
	for _, l := range raw[rule+1 : title] {
		rows = append(rows, shownRow{strings.TrimSpace(l), cells(raw[rule]) - cells(l)})
	}
	region := drawnRows(rows)
	if len(rows) == 0 || !strings.HasPrefix(rows[0].text, "$") {
		return shownSubject(wire.SubjectText, name, nil, false), region
	}
	rows[0].text = strings.TrimSpace(strings.TrimPrefix(rows[0].text, "$"))
	return shownSubject(wire.SubjectCommand, name, rows, true), region
}

var (
	vibeTool   = regexp.MustCompile(`^Permission for the \S+ tool$`)
	vibeLabels = regexp.MustCompile(`^Permission for the \S+ tool \(.*\)$`)
)

// vibeSubject is what Vibe's permission asks about: the rows between its
// title, which can wrap, and its first choice.
func vibeSubject(raw, lines []string, c Choice) (*wire.Subject, string) {
	title, _, _ := strings.Cut(c.Prompt, "\n")
	first := -1
	for i := len(lines) - 1; i >= 0 && first < 0; i-- {
		m := numberedRow.FindStringSubmatch(lines[i])
		if m != nil && m[3] == "1" && len(c.Options) > 0 && strings.HasPrefix(strings.TrimSpace(m[5]), c.Options[0].Label) {
			first = i
		}
	}
	top := boxTopAbove(raw, first)
	if first < 0 || top < 0 {
		return shownSubject(wire.SubjectText, title, nil, false), ""
	}
	var rows []shownRow
	for i := top + 1; i < first; i++ {
		if t := strings.TrimSpace(lines[i]); t != "" {
			rows = append(rows, shownRow{t, endRoom(raw[i])})
		}
	}
	region := drawnRows(rows)
	// The title's rows: up to the tool, and the labels in parentheses,
	// which may be a row of their own.
	head, n := "", 0
	for n < len(rows) && !vibeTool.MatchString(head) && !vibeLabels.MatchString(head) {
		head = strings.TrimSpace(head + " " + rows[n].text)
		n++
	}
	known := vibeLabels.MatchString(head)
	if !known && n < len(rows) && strings.HasPrefix(rows[n].text, "(") {
		// Labels name the command's first words: "(touch *)" over "touch
		// x.txt". Anything else in parentheses may be the command.
		stem, _, _ := strings.Cut(strings.Trim(rows[n].text, "()"), "*")
		if stem = strings.TrimSpace(stem); stem != "" && strings.HasSuffix(rows[n].text, ")") &&
			n+1 < len(rows) && strings.HasPrefix(rows[n+1].text, stem) {
			n, known = n+1, true
		}
	} else if !known {
		known = vibeTool.MatchString(head)
	}
	return shownSubject(wire.SubjectCommand, title, rows[n:], known), region
}
