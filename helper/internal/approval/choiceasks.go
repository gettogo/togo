package approval

import (
	"strings"

	"github.com/gettogo/togo/helper/internal/detect"
)

// Where each agent's dialog holds its question, from the recordings in
// detect/testdata/<agent>. A reader that does not find its place, or cannot
// tell where the question ends, gives nil: no question matches the dialog
// then, and nothing is typed.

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

// crushAsks reads the question up to the blank line under it.
func crushAsks(lines []string, c detect.Choice) []string {
	lines, ok := crushPane(lines)
	at := -1
	for i, l := range lines {
		if crushAsk.MatchString(l) {
			at = i
		}
	}
	if !ok || at < 0 {
		return nil
	}
	asks := until(lines, at, func(l string) bool { return strings.TrimSpace(l) == "" })
	if len(asks) == 0 {
		return nil
	}
	asks[0] = strings.TrimSpace(crushAsk.FindStringSubmatch(lines[at])[1])
	if asks[0] != c.Prompt {
		return nil
	}
	return asks
}

// crushPane is lines without the sidebar Crush draws beside them on a wide
// pane: the column where many lines go on after a gap. A line of the
// dialog with words across that column leaves no telling which are its
// own, and ok is false.
func crushPane(lines []string) (cut []string, ok bool) {
	starts := map[int]int{}
	for _, l := range lines {
		r := []rune(l)
		for p := 40; p < len(r); p++ {
			if r[p] != ' ' && r[p-1] == ' ' && r[p-2] == ' ' {
				starts[p]++
				break
			}
		}
	}
	col, most := 0, 5
	for p, n := range starts {
		if n > most || n == most && col > 0 && p < col {
			col, most = p, n
		}
	}
	if col == 0 {
		return lines, true
	}
	from := 0
	for i, l := range lines {
		if crushAsk.MatchString(l) {
			from = i
		}
	}
	cut = make([]string, len(lines))
	for i, l := range lines {
		r := []rune(l)
		if len(r) > col-2 && i >= from && strings.TrimSpace(string(r[col-2:min(col, len(r))])) != "" {
			return nil, false
		}
		cut[i] = strings.TrimRight(string(r[:min(col, len(r))]), " ")
	}
	return cut, true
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
func copilotField(lines, raw []string) (width int, f *textField) {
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
	return width, fieldRow(raw[rules[1]+1], copilotOther, width)
}

// fieldRow reads a field's one row: the caret, then nothing or the
// placeholder when it is empty, else the words.
//
// What a capture cannot show is a limit of this proof: the placeholder and
// the same words typed at the desk look alike, and tmux leaves out spaces
// at the end of a line, so words of ours with a space after them read as
// ours. Typed onto a placeholder's words ours would not read back, and
// Enter does not follow; a space after them goes with them. A row that does
// show spaces at its end is not as recorded, and not read.
func fieldRow(row, empty string, width int) *textField {
	if row != strings.TrimRight(row, " ") {
		return nil
	}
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
func copilotText(lines, raw []string) (dialog, bool) {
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
	f := fieldRow(strings.TrimPrefix(raw[low-1], " "), "", width)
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
	d.tabs = formTabs("copilot", lines)
	if at := d.strip(); at >= 0 {
		d.message = strings.Join(d.asks[:at], " ")
	}
	d.draft = f.holds != ""
	return d, true
}

// formTabs are the names in the strip of a form's questions, nil when the
// dialog draws none.
func formTabs(agent string, lines []string) []string {
	split := func(l string) []string {
		var out []string
		for _, t := range gaps.Split(strings.TrimSpace(l), -1) {
			t = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(t), "✓"))
			if in, ok := strings.CutPrefix(t, "["); ok {
				t = strings.TrimSuffix(in, "]")
			}
			if t != "" {
				out = append(out, t)
			}
		}
		return out
	}
	last := func(re func(string) bool) int {
		for i := len(lines) - 1; i >= 0; i-- {
			if re(lines[i]) {
				return i
			}
		}
		return -1
	}
	first := func(i int) string { // the first line with words after i
		for i++; i > 0 && i < len(lines); i++ {
			l := lines[i]
			if u, ok := unboxed(l); ok {
				l = u
			}
			if strings.TrimSpace(l) != "" {
				return l
			}
		}
		return ""
	}
	switch agent {
	case "copilot":
		head, foot := copilotSpan(lines)
		for i := head + 1; i < foot; i++ {
			if copilotStrip.MatchString(lines[i]) {
				return split(lines[i])
			}
		}
	case "vibe":
		if l := first(last(func(l string) bool { return strings.HasPrefix(strings.TrimSpace(l), "┌") })); copilotStrip.MatchString(strings.TrimSuffix(l, " ✓")) {
			return split(l)
		}
	case "omp":
		if l := first(last(ompTop.MatchString)); ompTabs.MatchString(l) {
			t := split(l)
			return t[:len(t)-1]
		}
	case "kimi":
		l := first(lastLine(lines, "question"))
		if t := split(kimiTick.ReplaceAllString(l, "")); len(t) > 1 && t[len(t)-1] == "Submit" {
			return t[:len(t)-1]
		}
	case "crush":
		at := last(crushAsk.MatchString)
		for i := at - 1; i >= 0 && i >= at-4; i-- {
			if t := strings.TrimSpace(lines[i]); strings.Contains(t, "││") {
				var out []string
				for _, n := range strings.Split(strings.Trim(t[:strings.LastIndex(t, "│")], "│"), "││") {
					out = append(out, strings.TrimSpace(n))
				}
				return out[:len(out)-1] // the last one is Confirm
			}
		}
	}
	return nil
}
