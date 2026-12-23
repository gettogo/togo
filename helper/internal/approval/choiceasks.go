package approval

import (
	"strings"

	"github.com/gettogo/togo/helper/internal/detect"
)

// Where each agent's dialog holds its question, from the recordings in
// detect/testdata/<agent>. A reader that does not find its place gives nil,
// and the first line detect reads stands alone; a question of more lines
// is then not matched, and nothing is typed.

func clineAsks(lines []string, c detect.Choice) []string {
	i := lastLine(lines, "Cline is asking a question")
	return until(lines, i+1, func(l string) bool {
		row := strings.HasPrefix(l, "  > ") || strings.HasPrefix(l, "    ")
		return row && strings.TrimSpace(strings.TrimPrefix(l, "  > ")) == c.Options[0].Label
	})
}

func vibeAsks(lines []string, c detect.Choice) []string {
	top := -1
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "┌") {
			top = i
		}
	}
	if top < 0 {
		return nil
	}
	in := make([]string, 0, len(lines)-top)
	for _, l := range lines[top+1:] {
		u, ok := unboxed(l)
		if !ok {
			break
		}
		in = append(in, u)
	}
	asks := until(in, 0, firstRow.MatchString)
	if c.Tabs > 0 && len(asks) > 0 {
		asks = asks[1:]
	}
	return asks
}

func kimiAsks(lines []string) []string {
	head := lastLine(lines, "question")
	if head < 0 {
		return nil
	}
	for i := head + 1; i < len(lines); i++ {
		if !kimiAsk.MatchString(lines[i]) {
			continue
		}
		asks := until(lines, i, kimiFirst.MatchString)
		if len(asks) == 0 {
			return nil
		}
		asks[0] = strings.TrimPrefix(asks[0], "? ")
		if n := len(asks) - 1; n > 0 && asks[n] == "Type your answer, then press Enter to save." {
			asks = asks[:n]
		}
		return asks
	}
	return nil
}

// droidAsks reads the question right above the rows: the lines at its own
// indent, since the transcript runs on above it with no line between.
func droidAsks(lines []string, c detect.Choice) []string {
	row := -1
	for i, l := range lines {
		if firstRow.MatchString(l) {
			row = i
		}
	}
	end := row - 1
	for end >= 0 && strings.TrimSpace(lines[end]) == "" {
		end--
	}
	if end < 0 || strings.TrimSpace(lines[end]) != c.Prompt {
		return nil
	}
	in := func(l string) int { return len(l) - len(strings.TrimLeft(l, " ")) }
	var asks []string
	for i := end; i >= 0 && strings.TrimSpace(lines[i]) != "" && in(lines[i]) == in(lines[end]); i-- {
		asks = append([]string{strings.TrimSpace(lines[i])}, asks...)
	}
	return asks
}

// crushAsks reads the question up to the blank line under it. A wide pane
// draws a sidebar beside it, which only the first line is read without: a
// question that goes on below it there is not matched.
func crushAsks(lines []string, c detect.Choice) []string {
	at := -1
	for i, l := range lines {
		if crushAsk.MatchString(l) {
			at = i
		}
	}
	if at < 0 {
		return nil
	}
	if strings.TrimSpace(crushAsk.FindStringSubmatch(lines[at])[1]) == c.Prompt {
		asks := until(lines, at, func(l string) bool { return strings.TrimSpace(l) == "" })
		if len(asks) > 0 {
			asks[0] = c.Prompt
		}
		return asks
	}
	if at+1 < len(lines) {
		next := []rune(lines[at+1])
		if left := strings.TrimSpace(string(next[:min(len(next), 40)])); left != "" {
			return []string{c.Prompt, left}
		}
	}
	return []string{c.Prompt}
}

func ompAsks(lines []string) []string {
	top := -1
	for i, l := range lines {
		if ompTop.MatchString(l) {
			top = i
		}
	}
	if top < 0 {
		return nil
	}
	var in []string
	for _, l := range lines[top+1:] {
		if u, ok := unboxed(l); ok {
			l = u
		}
		in = append(in, l)
	}
	asks := until(in, 0, ompRule.MatchString)
	if len(asks) > 1 && ompTabs.MatchString(asks[0]) {
		asks = asks[1:]
	}
	return asks
}

func copilotAsks(lines []string, c detect.Choice) []string {
	head, foot := copilotSpan(lines)
	if foot < 0 {
		return nil
	}
	top := foot - 1
	for top > head && strings.TrimSpace(lines[top]) == "" {
		top--
	}
	top -= len(c.Options) - 1
	if top <= head {
		return nil
	}
	return until(lines[:top+1], head+1, func(l string) bool { return l == lines[top] })
}

// copilotSpan is the lines of the form's head and of its key hints.
func copilotSpan(lines []string) (head, foot int) {
	head = lastLine(lines, copilotHead)
	for i := head + 1; head >= 0 && i < len(lines); i++ {
		if copilotFoot.MatchString(lines[i]) {
			return head, i
		}
	}
	return head, -1
}

// copilotField reads the field that opens under the form while the cursor
// is on its Other row (copilot/real-ask-other-selected.txt, and with words
// adapters/copilot/testdata/screens/real-ask-other-typed.txt): one row
// between two rules, the last thing on the pane.
func copilotField(lines []string) (width int, f *textField) {
	_, foot := copilotSpan(lines)
	if foot < 0 {
		return 0, nil
	}
	var rules []int
	for i := foot + 1; i < len(lines); i++ {
		if isRule(lines[i]) {
			rules = append(rules, i)
			width = max(width, len([]rune(strings.TrimSpace(lines[i]))))
		}
	}
	if len(rules) != 3 || rules[1] != rules[0]+1 || rules[2] != rules[1]+2 || rules[2] != len(lines)-1 {
		return width, nil
	}
	return width, fieldRow(lines[rules[1]+1], copilotOther, width)
}

// fieldRow reads a field's one row: the caret, then nothing or the
// placeholder when it is empty, else the words.
func fieldRow(row, empty string, width int) *textField {
	words, ok := strings.CutPrefix(row, "❯")
	if !ok || words != "" && words[0] != ' ' {
		return nil
	}
	words = strings.TrimPrefix(words, " ")
	if words == empty {
		words = ""
	}
	return &textField{holds: words, room: width - 3}
}

// copilotText reads a form's field that only takes words, which detect
// tells as waiting (copilot/real-ask-batch-text.txt): its name and
// description over one row between two rules, inside the form.
func copilotText(lines []string) (dialog, bool) {
	head, foot := copilotSpan(lines)
	if foot < head+6 || strings.Contains(lines[foot], "↑/↓") {
		return dialog{}, false
	}
	low := foot - 1
	for low > head && strings.TrimSpace(lines[low]) == "" {
		low--
	}
	if low-2 <= head || !isRule(lines[low]) || !isRule(lines[low-2]) {
		return dialog{}, false
	}
	for _, l := range lines[foot+1:] {
		if strings.TrimSpace(l) != "" && !isRule(l) && !strings.HasPrefix(l, " cancel") {
			return dialog{}, false
		}
	}
	width := len([]rune(strings.TrimSpace(lines[low])))
	f := fieldRow(strings.TrimPrefix(lines[low-1], " "), "", width)
	asks := until(lines[:low-1], head+1, func(l string) bool { return l == lines[low-2] })
	if f == nil || len(asks) == 0 {
		return dialog{}, false
	}
	d := dialog{agent: "copilot", asks: asks, field: f, width: width}
	d.Prompt, d.InPlace = asks[0], true
	d.Options = []detect.ChoiceOption{{Text: true}}
	for _, l := range asks {
		if copilotStrip.MatchString(l) {
			d.Tabs = 1
			break
		}
	}
	return d, true
}
