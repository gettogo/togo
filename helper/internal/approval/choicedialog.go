package approval

import (
	"regexp"
	"slices"
	"strings"

	"github.com/gettogo/togo/helper/internal/detect"
)

// dialog is a selection dialog as a capture shows it: what
// detect.ParseChoice reads, whose agent draws it, its question whole, and
// the text field that is open in it.
type dialog struct {
	detect.Choice
	// agent is whose dialog it is, "" for a list only drawn like one.
	agent string
	// asks are the lines of the question, from the dialog's head to its
	// first row, blank ones left out: a pane narrower than the question
	// folds it over several.
	asks []string
	// field is the open text field, nil when none is.
	field *textField
	// width is the cells of the dialog's widest rule, 0 unread.
	width int
}

// textField is an open one-line text field: what it holds, "" when it is
// empty, and the cells its words may take.
type textField struct {
	holds string
	room  int
}

const copilotHead = "Copilot needs information."

var (
	copilotFoot  = regexp.MustCompile(`\benter accept\b.*·`)
	copilotStrip = regexp.MustCompile(`^\s*(?:\S.*\s{2,})?\[[^\]]+\](?:\s{2,}\S.*)?$`)
	copilotOther = "Type your answer..."
	kimiAsk      = regexp.MustCompile(`^\s*\? `)
	kimiFirst    = regexp.MustCompile(`^\s*(?:→\s+)?\[(?:\d{1,2}|[ ✓xX])\]\s`)
	vibeFoot     = regexp.MustCompile(`↑↓/jk navigate`)
	firstRow     = regexp.MustCompile(`^\s*1\.\s`)
	crushAsk     = regexp.MustCompile(`^\s{0,3}\?\s+(\S.*)$`)
	crushFoot    = regexp.MustCompile(`^\s*\[ prev tab • \] next tab\b|^\s*↑ scroll • ←/→ switch\b`)
	droidFoot    = regexp.MustCompile(`Space/Enter/1[–-]9 Select`)
	ompTop       = regexp.MustCompile(`^\s*╭─+ Ask ─+╮\s*$`)
	ompTabs      = regexp.MustCompile(`\S\s{4}Submit$`)
	ompRule      = regexp.MustCompile(`^\s*├─+┤\s*$`)
)

// readDialog reads the selection dialog at the bottom of screen.
func readDialog(screen string) (dialog, bool) {
	lines := strings.Split(strings.TrimRight(screen, "\n "), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \r")
	}
	if d, ok := copilotText(lines); ok {
		return d, true
	}
	c, ok := detect.ParseChoice(screen)
	if !ok {
		return dialog{}, false
	}
	d := dialog{Choice: c, asks: []string{c.Prompt}}
	near := lines[max(0, len(lines)-12):]
	has := func(re *regexp.Regexp) bool { return slices.ContainsFunc(near, re.MatchString) }
	var asks []string
	switch {
	case c.InPlace && lastLine(lines, "Cline is asking a question") >= 0:
		d.agent, asks = "cline", clineAsks(lines, c)
	case c.Digits && has(vibeFoot):
		d.agent, asks = "vibe", vibeAsks(lines, c)
	case c.Digits && c.Next == "Tab":
		d.agent, asks = "kimi", kimiAsks(lines)
	case c.Digits && has(droidFoot):
		d.agent, asks = "droid", droidAsks(lines, c)
	case !c.Digits && has(crushFoot):
		d.agent, asks = "crush", crushAsks(lines, c)
	case !c.Digits && lastLine(lines, copilotHead) >= 0 && has(copilotFoot):
		d.agent, asks = "copilot", copilotAsks(lines, c)
		d.width, d.field = copilotField(lines)
	default:
		if asks = ompAsks(lines); asks != nil {
			d.agent = "omp"
		}
	}
	if len(asks) > 0 {
		d.asks = asks
	}
	return d, true
}

// asksFor reports whether d asks a's question: every word of it, over
// however many lines, and no other.
func (d dialog) asksFor(a AskAnswer) bool {
	if d.agent != "copilot" || a.Above == "" {
		return sameQuestion(d.question(), a.Prompt)
	}
	// Copilot draws the form's message, the tabs of its fields, the field's
	// name on a line of its own and its description. The record of a form's
	// first field has the message last, of a later one not at all; of one
	// field alone it has the message and the description, not the name.
	strip := slices.IndexFunc(d.asks, func(l string) bool { return copilotStrip.MatchString(l) })
	named := func(l string) bool { return sameQuestion(strings.TrimSuffix(strings.TrimSpace(l), ":"), a.Above) }
	if d.Tabs == 0 {
		if sameQuestion(d.question(), a.Prompt) {
			return true // the plan's review, which names no field
		}
		for i, l := range d.asks {
			if named(l) && sameQuestion(strings.Join(slices.Delete(slices.Clone(d.asks), i, i+1), " "), a.Prompt) {
				return true
			}
		}
		return false
	}
	if strip < 0 || strip+1 >= len(d.asks) || !named(d.asks[strip+1]) {
		return false
	}
	field := a.Above + " " + strings.Join(d.asks[strip+2:], " ")
	return sameQuestion(field, a.Prompt) || sameQuestion(field+" "+strings.Join(d.asks[:strip], " "), a.Prompt)
}

func (d dialog) question() string { return strings.Join(d.asks, " ") }

// same reports whether d is the dialog o was, whatever its cursor is on:
// the same question whole, the same rows and, where several are picked,
// the same ticks. The text row's words are the dialog's own, and change.
func (d dialog) same(o dialog) bool {
	if d.agent != o.agent || d.Review != o.Review || d.Multi != o.Multi || d.TextRow != o.TextRow || d.Tabs != o.Tabs ||
		!sameQuestion(d.question(), o.question()) || len(d.Options) != len(o.Options) {
		return false
	}
	for i, x := range d.Options {
		y := o.Options[i]
		if x.Text != y.Text || !x.Text && x.Label != y.Label || d.Multi && x.Checked != y.Checked {
			return false
		}
	}
	return true
}

func lastLine(lines []string, words string) int {
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) == words {
			return i
		}
	}
	return -1
}

// unboxed is l without the side borders of the box around it.
func unboxed(l string) (string, bool) {
	t := strings.TrimSpace(l)
	in, ok := strings.CutPrefix(t, "│")
	if in, ok = strings.CutSuffix(in, "│"); !ok || len(t) < 2*len("│") {
		return l, false
	}
	return strings.TrimRight(in, " "), true
}

// until is the lines with words from lines[i] on, up to the first that
// ends them; nil when none does.
func until(lines []string, i int, ends func(string) bool) []string {
	var out []string
	for ; i < len(lines); i++ {
		if ends(lines[i]) {
			return out
		}
		if strings.TrimSpace(lines[i]) != "" {
			out = append(out, strings.TrimSpace(lines[i]))
		}
	}
	return nil
}

func isRule(l string) bool {
	t := strings.TrimSpace(l)
	return len([]rune(t)) >= 10 && strings.Trim(t, "─") == ""
}
