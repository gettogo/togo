package detect

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/gettogo/togo/helper/internal/wire"
)

// Cline, Crush, Cursor CLI and Mistral Vibe draw what they ask about over
// as many rows as it takes. All rows on screen are read, as drawn: a row
// that wrapped and one that ends in a new line look the same, so neither is
// joined. What decides whether the request is whole is whether the dialog
// can have had more to draw. Cline 3.0.77 and Vibe 3.1 leave rows out
// without a sign, once their dialog is as tall as they let it be; Crush
// 0.100 draws a scroll bar beside the rows. No recording shows a long
// command of Cursor's, so more than one row of it, or one that ends at the
// pane's edge, counts as cut.

// shownSubject is the subject of a dialog that draws rows of what it asks
// about. known is false when there may be more than the rows on screen.
// With no row to read the subject is the dialog's title, marked as cut.
func shownSubject(kind, title string, rows []string, known bool) *wire.Subject {
	rows = trimRows(rows)
	whole := strings.Join(rows, "\n")
	s := NewSubject(kind, whole)
	if s == nil {
		if s = NewSubject(wire.SubjectText, title); s != nil {
			s.Omitted = -1
		}
		return s
	}
	s.Omitted = 0
	if s.Text != whole {
		s.Whole = whole
	}
	if !known {
		s.Omitted = -1 // how much more is not on screen
	}
	return s
}

// trimRows drops the blank rows around rows.
func trimRows(rows []string) []string {
	for len(rows) > 0 && strings.TrimSpace(rows[0]) == "" {
		rows = rows[1:]
	}
	for len(rows) > 0 && strings.TrimSpace(rows[len(rows)-1]) == "" {
		rows = rows[:len(rows)-1]
	}
	return rows
}

// paneLines are all rows of a capture, blank ones too: as many as the pane
// has, or fewer when a capture lost the blank ones at its end.
func paneLines(screen string) []string {
	if len(screen) > maxScreenBytes {
		screen = screen[len(screen)-maxScreenBytes:]
	}
	lines := strings.Split(strings.TrimSuffix(ansiSeq.ReplaceAllString(screen, ""), "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(stripControls(l), " ")
	}
	return lines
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

// clineIndent is less than the indentation of a permission's preview, so a
// line of a command is not taken for the dialog's heading.
const clineIndent = 3

func indent(l string) int { return len(l) - len(strings.TrimLeft(l, " ")) }

// clineFrame is the rows of Cline's dialog besides its preview: its title,
// question, tool and buttons, each between blank rows.
const clineFrame = 10

// clineMost is the most rows Cline 3.0.77 gives its dialog in a pane of
// rows. A dialog that needs more loses blank rows and rows of its preview,
// and nothing on screen says so (testdata/cline/real-long-*.txt).
func clineMost(rows int) int { return max(7, min(14, rows*38/100)) }

// clineRows is the preview between head, the dialog's title, and btn, its
// buttons, and whether it is all of it: every blank row is in its place and
// the dialog could still have grown by a row.
func clineRows(pane []string, head, btn int) (rows []string, known bool) {
	blank := func(i int) bool { return i < btn && pane[i] == "" }
	from := head + 1
	for n := 0; from < btn && n < 2; from++ { // the question and the tool
		if pane[from] != "" {
			n++
		}
	}
	rows = trimRows(slices.Clone(pane[from:btn]))
	known = from == head+5 && blank(head+1) && blank(head+3) && blank(head+5) && blank(btn-1) &&
		len(rows) == btn-1-(head+6) && clineFrame+len(rows) < clineMost(len(pane))
	for i, l := range rows {
		rows[i] = strings.TrimPrefix(l, " ")
	}
	return rows, known
}

// clinePath reports a preview that is one path of at most 64 characters, on
// a pane where that takes one row: there is no second one to leave out.
func clinePath(tool string, pane []string) bool {
	width := 0
	for _, l := range pane {
		width = max(width, cells(l))
	}
	return (tool == "editor" || tool == "edit" || tool == "write") && width > 64+clineIndent
}

// clinePermission reads Cline's tool approval; y approves, n denies.
func clinePermission(screen string) (Prompt, bool) {
	lines := paneLines(screen)
	n := len(lines)
	btn := -1
	for i, seen := n-1, 0; i >= 0 && seen < 6; i-- {
		if lines[i] != "" {
			seen++
		}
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
		if strings.TrimSpace(lines[i]) == "Cline needs permission" && indent(lines[i]) < clineIndent {
			head = i
			break
		}
	}
	if head < 0 {
		return Prompt{}, false
	}
	var named []string // the question, then the tool
	for i := head + 1; i < btn && len(named) < 2; i++ {
		if t := strings.TrimSpace(lines[i]); t != "" {
			named = append(named, t)
		}
	}
	if len(named) == 0 {
		return Prompt{}, false
	}
	p := Prompt{Kind: KindPermission, Title: named[0],
		Options: []wire.Option{{N: 1, Label: "Approve", Role: wire.RoleApprove}, {N: 2, Label: "Deny", Role: wire.RoleDeny}},
		Keys:    map[int][]string{1: {"y"}, 2: {"n"}}}
	kind := wire.SubjectText
	if len(named) > 1 {
		kind = SubjectKindForTool(named[1])
	}
	rows, known := clineRows(lines, head, btn)
	p.region = strings.Join(rows, "\n")
	if len(rows) > 0 {
		rows[0] = strings.TrimSpace(rows[0])
		if c, ok := strings.CutPrefix(rows[0], "$ "); ok {
			kind, rows[0] = wire.SubjectCommand, c
		} else {
			// Anything else has a limit of its own, and dots where it was cut.
			known = (known || len(rows) == 1 && clinePath(named[1], lines)) &&
				!cutDots.MatchString(rows[len(rows)-1]) && !strings.HasPrefix(rows[0], ".../")
		}
	}
	p.Subject = shownSubject(kind, p.Title, rows, known)
	return p, true
}

// cursorRule is the rule over Cursor's dialog. It starts at the pane's
// edge, where no row of the command does.
var cursorRule = regexp.MustCompile(`^─{10,}$`)

// edgeRoom is the most blank cells a row cut at the pane's edge leaves: a
// dialog's padding, and one more where a wide character did not fit.
const edgeRoom = 3

// cutDots matches a row that ends in the dots of a cut, with or without
// the folder Cursor adds, but not Go's "./...".
var cutDots = regexp.MustCompile(`(^|[^/])\.\.\.( in \S+)?$`)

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
	var rows []string
	for _, l := range raw[rule+1 : title] {
		rows = append(rows, strings.TrimSpace(l))
	}
	region := strings.Join(rows, "\n")
	if len(rows) == 0 || !strings.HasPrefix(rows[0], "$") {
		return shownSubject(wire.SubjectText, name, nil, false), region
	}
	known := len(rows) == 1 && cells(raw[rule])-cells(raw[rule+1]) > edgeRoom &&
		!strings.Contains(rows[0], "…") && !cutDots.MatchString(rows[0])
	rows[0] = strings.TrimSpace(strings.TrimPrefix(rows[0], "$"))
	return shownSubject(wire.SubjectCommand, name, rows, known), region
}

// vibeMost is the most rows Vibe 3.1 gives a permission's box in a pane of
// rows, its edges included. It leaves out the rows that do not fit, with a
// scroll mark for a moment at most (testdata/vibe/real-long-*.txt).
func vibeMost(rows int) int { return rows * 7 / 10 }

// vibeTitle starts a permission; labels in parentheses follow its tool.
var vibeTitle = regexp.MustCompile(`^Permission for the (\S+) tool$`)

// vibeLabel is how the labels start: the words a rule would allow, or why
// it asks. Labels on a row of their own have to read like them, since a
// command can start with a parenthesis too.
var vibeLabel = regexp.MustCompile(`^\(([^()&|;,]* \*|shell syntax requiring approval: |outside workdir \()`)

// vibeScroll is the scroll mark Vibe draws for a moment in the last column
// of a box whose rows do not all fit.
var vibeScroll = regexp.MustCompile(`[▀-▟]$`)

// endRoom is the blank cells at the end of a boxed row, before its edge.
func endRoom(raw string) int {
	inner := strings.TrimSuffix(strings.TrimRight(raw, " "), "│")
	return cells(inner) - cells(strings.TrimRight(inner, " "))
}

// vibeTop is the top edge of the box that holds line i, -1 when it is not
// on screen.
func vibeTop(raw []string, i int) int {
	for ; i >= 0; i-- {
		t := strings.TrimSpace(raw[i])
		if strings.HasPrefix(t, "┌") || strings.HasPrefix(t, "╭") {
			return i
		}
		if !strings.HasPrefix(t, "│") {
			break
		}
	}
	return -1
}

// vibeHead is how many of rows, each at most width wide, are the title of
// a permission, and whether that is certain.
func vibeHead(rows []string, width int) (n int, known bool) {
	head, open := "", 0
	for n < len(rows) {
		row := strings.TrimSpace(rows[n])
		if n > 0 {
			// The title goes on only where its next word did not fit.
			word, _, _ := strings.Cut(row, " ")
			if cells(strings.TrimSpace(rows[n-1]))+1+cells(word) <= width {
				return n, vibeTitle.MatchString(head)
			}
			if vibeTitle.MatchString(head) && !vibeLabel.MatchString(strings.TrimSpace(strings.Join(rows[n:], " "))) {
				return n, !strings.HasPrefix(row, "(")
			}
		}
		head = strings.TrimSpace(head + " " + row)
		open += strings.Count(row, "(") - strings.Count(row, ")")
		n++
		if open < 0 {
			return n, false
		}
		if open == 0 && strings.HasSuffix(row, ")") {
			return n, true
		}
	}
	return n, false
}

// vibeSubject is what Vibe's permission asks about: the rows between its
// title, which can wrap, and its first choice.
func vibeSubject(screen string, c Choice) (*wire.Subject, string) {
	pane := paneLines(screen)
	title, _, _ := strings.Cut(c.Prompt, "\n")
	first := -1
	for i := len(pane) - 1; i >= 0 && first < 0; i-- {
		m := numberedRow.FindStringSubmatch(unbox(pane[i]))
		if m != nil && m[3] == "1" && len(c.Options) > 0 && strings.HasPrefix(strings.TrimSpace(m[5]), c.Options[0].Label) {
			first = i
		}
	}
	top, end := vibeTop(pane, first), first
	for end >= 0 && end < len(pane) && strings.HasPrefix(strings.TrimSpace(pane[end]), "│") {
		end++ // the bottom edge
	}
	if first < 0 || top < 0 {
		return shownSubject(wire.SubjectText, title, nil, false), ""
	}
	var rows []string
	scrolls := false
	for _, l := range pane[top+1 : first] {
		row := strings.TrimPrefix(unbox(l), " ")
		if vibeScroll.MatchString(row) && endRoom(l) == 1 {
			row, scrolls = strings.TrimRight(vibeScroll.ReplaceAllString(row, ""), " "), true
		}
		rows = append(rows, row)
	}
	region := strings.Join(rows, "\n")
	n, known := vibeHead(rows, cells(strings.TrimSpace(pane[top]))-4)
	known = known && !scrolls && end-top+1 < vibeMost(len(pane))
	head, _, _ := strings.Cut(strings.Join(rows[:n], " "), " (")
	kind := wire.SubjectCommand
	if m := vibeTitle.FindStringSubmatch(head); m == nil {
		known = false
	} else if !RunsCommand(m[1]) {
		kind = SubjectKindForTool(toolName(m[1]))
		if len(trimRows(rows[n:])) > 1 {
			known = false // only a shell command's rows are recorded
		}
	}
	return shownSubject(kind, title, rows[n:], known), region
}
