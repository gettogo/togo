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
// and a key footer. The cursor is a colour only.
//
// Every single-choice question of as many options ends in the same row,
// so the question itself has to be the title: titled by its last line, the
// next question looked like the one before it still waiting.
//
// The dialog is reported with nothing to press. A digit would pick a row,
// but the same question can be asked again at once and its dialog looks
// the same: only the question the server names tells them apart, and the
// phone answers that one.

const (
	formHeader = "Questions"
	// formUntitled titles a dialog whose question is not in view.
	formUntitled = "Waiting for an answer"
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
	if whole && tabs && len(parts) > 0 {
		parts = parts[1:]
	}
	if len(parts) == 0 {
		return Prompt{}, false
	}
	f := &wire.FormDialog{Whole: whole}
	p := Prompt{Kind: KindWaiting, Title: formUntitled, Keys: map[int][]string{}, ReadOnly: true, Form: f}
	// The field is open: its row holds the words typed so far.
	typing := slices.Contains(keys, "close")
	if !formRows(f, parts[len(parts)-1], typing) {
		f.Review = headed && tabs
		return p, f.Review
	}
	if whole {
		var question []string
		for _, l := range slices.Concat(parts[:len(parts)-1]...) {
			question = append(question, strings.TrimSpace(l))
		}
		f.Question = normalise(strings.Join(question, " "))
	}
	if f.Question != "" {
		p.Title = f.Question
	}
	return p, true
}

// formRows reads the numbered rows of a dialog into f, each with every
// line under it. It reports false for lines that are not such rows.
func formRows(f *wire.FormDialog, lines []string, typing bool) bool {
	last := 0
	for _, l := range lines {
		m := formRow.FindStringSubmatch(l)
		if m == nil {
			if !formCont.MatchString(l) {
				return false
			}
			if n := len(f.Rows); n > 0 {
				text, picked := unticked(l)
				f.Rows[n-1].Text += " " + text
				f.Rows[n-1].Picked = f.Rows[n-1].Picked || picked
			} else if f.Whole {
				return false
			}
			continue
		}
		n, _ := strconv.Atoi(m[1])
		if last != 0 && n != last+1 || last == 0 && f.Whole && n != 1 {
			return false
		}
		last = n
		text, picked := unticked(m[3])
		f.Rows = append(f.Rows, wire.FormRow{N: n, Text: text, Picked: picked || m[2] == "✓"})
	}
	if last == 0 {
		return false
	}
	if n := len(f.Rows) - 1; typing || ownRow.MatchString(f.Rows[n].Text) {
		f.Own, f.Rows = true, f.Rows[:n]
	}
	return true
}

// ownRow is the last row before anything is typed in it.
var ownRow = regexp.MustCompile(`(?i)^type your own answer$`)

// unticked is a line's text without the mark of a picked row at its end.
func unticked(l string) (string, bool) {
	t, picked := strings.CutSuffix(strings.TrimSpace(l), "✓")
	return normalise(t), picked
}

// formDrawn is all a dialog in view asks: the question and every choice
// with its description. Marks and words being typed are left out, so the
// desk moving about in it does not make it another prompt.
func formDrawn(f *wire.FormDialog) string {
	out := []string{f.Question}
	for _, r := range f.Rows {
		out = append(out, strconv.Itoa(r.N)+". "+r.Text)
	}
	return strings.Join(out, "\n")
}
