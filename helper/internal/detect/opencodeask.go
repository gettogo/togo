package detect

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/wire"
)

// OpenCode's question dialog (real captures of 2.2.5 in
// testdata/opencode/v2): a block with a bar on its left, "Questions", a tab
// strip when there are several questions or a multi-select, the question,
// numbered rows with their descriptions under them, "Type your own answer"
// and a key footer. The cursor is a colour only. On a single question a
// digit picks its row and sends it.
//
// Every single-choice question of as many options ends in the same row,
// so the question itself has to be the title: titled by its last line, the
// next question looked like the one before it still waiting.

// FormDialog is what OpenCode's question dialog shows, to tell which open
// question of the session it is.
type FormDialog struct {
	// Titled: the prompt's title is the question as drawn. Not on the
	// review page, nor when the pane cuts the question off.
	Titled bool
	// Review is the page after the last question.
	Review bool
	// Rows are the numbered rows in view without the own-answer row: the
	// first line of each, which a long label goes on from.
	Rows []FormRow
}

// FormRow is one numbered row.
type FormRow struct {
	N    int
	Text string
}

const (
	formHeader = "Questions"
	// formUntitled titles a dialog whose question is not in view.
	formUntitled = "OpenCode is asking"
	// formLines bounds how far up a dialog is read.
	formLines = 200
	// sidebarFrom is the least column OpenCode's sidebar starts at; it is
	// drawn on the dialog's own lines in a wide pane.
	sidebarFrom = 70
)

var (
	formRow  = regexp.MustCompile(`^ {1,3}(\d{1,2})\. (?:\[([ ✓])\] )?(\S.*)$`)
	formCont = regexp.MustCompile(`^ {5,}\S`)
	wideGap  = regexp.MustCompile(` {6,}`)
)

// formKeys are the words a dialog's footer is made of. A narrow pane wraps
// each hint in a column of its own, so they are read as a set.
var formKeys = []string{"↑↓", "⇆", "tab", "select", "enter", "submit", "confirm", "toggle", "esc", "dismiss", "close"}

// formFooter reads a footer's words, sorted; false when a line of it holds
// anything else.
func formFooter(lines []string) ([]string, bool) {
	words := strings.Fields(strings.Join(lines, " "))
	for _, w := range words {
		if !slices.Contains(formKeys, w) {
			return nil, false
		}
	}
	slices.Sort(words)
	return words, slices.Contains(words, "enter") && slices.Contains(words, "esc")
}

// pickFooter is the footer of a single question whose rows take a digit.
var pickFooter = []string{"dismiss", "enter", "esc", "select", "submit", "↑↓"}

// withoutSidebar cuts what a wide pane draws right of the dialog.
func withoutSidebar(l string) string {
	for _, m := range wideGap.FindAllStringIndex(l, -1) {
		if utf8.RuneCountInString(l[:m[1]]) >= sidebarFrom {
			return strings.TrimRight(l[:m[0]], " ")
		}
	}
	return l
}

// formBlock is the text of the barred block at the bottom of screen, and
// whether its first line is in view.
func formBlock(screen string) (lines []string, whole bool) {
	if len(screen) > maxScreenBytes {
		screen = screen[len(screen)-maxScreenBytes:]
	}
	all := strings.Split(ansiSeq.ReplaceAllString(screen, ""), "\n")
	for i := len(all) - 1; i >= 0 && len(lines) < formLines; i-- {
		l := withoutSidebar(strings.TrimRight(stripControls(all[i]), " \t"))
		t, barred := strings.CutPrefix(strings.TrimLeft(l, " "), "┃")
		if !barred {
			if len(lines) > 0 {
				whole = true
				break
			}
			if strings.TrimSpace(l) != "" {
				return nil, false
			}
			continue
		}
		lines = append(lines, t)
	}
	slices.Reverse(lines)
	return lines, whole
}

// matchFormDialog reads OpenCode's question dialog.
func matchFormDialog(screen string) (Prompt, bool) {
	block, whole := formBlock(screen)
	var parts [][]string // runs of lines between blank ones
	open := false
	for _, l := range block {
		if strings.TrimSpace(l) == "" {
			open = false
			continue
		}
		if !open {
			parts = append(parts, nil)
			open = true
		}
		parts[len(parts)-1] = append(parts[len(parts)-1], l)
	}
	if len(parts) < 2 {
		return Prompt{}, false
	}
	foot := parts[len(parts)-1]
	keys, ok := formFooter(foot)
	if !ok {
		return Prompt{}, false
	}
	parts = parts[:len(parts)-1]
	headed := whole && len(parts[0]) == 1 && strings.TrimSpace(parts[0][0]) == formHeader
	if headed {
		parts = parts[1:]
	}
	tabs := slices.Contains(keys, "⇆")
	if headed && tabs && len(parts) > 0 {
		parts = parts[1:]
	}
	p := Prompt{Kind: KindWaiting, Title: formUntitled, Keys: map[int][]string{}, ReadOnly: true, Form: &FormDialog{}}
	if len(parts) == 0 {
		return Prompt{}, false
	}
	rows, own, plain, ok := formRows(parts[len(parts)-1], widest(block)-2)
	if !ok {
		p.Form.Review = headed && tabs
		return p, p.Form.Review
	}
	p.Form.Rows = rows
	var question []string
	for _, l := range slices.Concat(parts[:len(parts)-1]...) {
		question = append(question, strings.TrimSpace(l))
	}
	if !headed || len(question) == 0 || firstRow(rows, own) != 1 {
		return p, true
	}
	p.Title, p.Form.Titled = strings.Join(question, " "), true
	if !plain || !slices.Equal(keys, pickFooter) || len(rows) < 2 || len(rows) > maxOptions {
		return p, true
	}
	p.Kind, p.ReadOnly = KindQuestion, false
	for _, r := range rows {
		p.Options = append(p.Options, wire.Option{N: r.N, Label: r.Text, Role: roleOf(r.Text)})
		p.Keys[r.N] = []string{strconv.Itoa(r.N)}
	}
	return p, true
}

// firstRow is the number of the first row in view.
func firstRow(rows []FormRow, own int) int {
	if len(rows) > 0 {
		return rows[0].N
	}
	return own
}

func widest(lines []string) int {
	n := 0
	for _, l := range lines {
		n = max(n, utf8.RuneCountInString(l))
	}
	return n
}

// formRows reads the numbered rows of a dialog. own is the number of the
// row that takes typed words, 0 without one. plain means each row's text
// is its whole label and nothing is picked or typed yet: a label that may
// go on in the line under it, where its description is drawn the same,
// is not known in full.
func formRows(lines []string, width int) (rows []FormRow, own int, plain, ok bool) {
	plain = true
	last := 0
	for i, l := range lines {
		m := formRow.FindStringSubmatch(l)
		if m == nil {
			// A line under a row; above the first one, the end of a row
			// the pane cuts off.
			if !formCont.MatchString(l) {
				return nil, 0, false, false
			}
			if i > 0 && formRow.MatchString(lines[i-1]) {
				next := utf8.RuneCountInString(strings.Fields(l)[0])
				if utf8.RuneCountInString(lines[i-1])+1+next > width || wideRunes(lines[i-1]) {
					plain = false
				}
			}
			continue
		}
		n, _ := strconv.Atoi(m[1])
		if last != 0 && n != last+1 || own != 0 {
			return nil, 0, false, false
		}
		last = n
		text := strings.TrimSpace(m[3])
		if m[2] != "" || strings.HasSuffix(text, "✓") {
			plain = false
			text = strings.TrimSpace(strings.TrimSuffix(text, "✓"))
		}
		if textRow.MatchString(text) && i == len(lines)-1 {
			own = n
			continue
		}
		rows = append(rows, FormRow{N: n, Text: text})
	}
	return rows, own, plain, last != 0
}

// wideRunes reports text a terminal may draw wider than its count of
// characters, or break without a space.
func wideRunes(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r >= 0x1100 }) >= 0
}
