package engine

import (
	"regexp"
	"strings"

	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// maxFramedRows bounds the rows of one framed draft.
const maxFramedRows = 40

// framedInput is a compiled spec.Framed.
type framedInput struct {
	rule, line, more *regexp.Regexp
}

func compileFramed(f *spec.Framed) *framedInput {
	if f == nil {
		return nil
	}
	rule, e1 := regexp.Compile(f.Rule)
	line, e2 := regexp.Compile(f.Line)
	more, e3 := regexp.Compile(f.More)
	if e1 != nil || e2 != nil || e3 != nil {
		return nil
	}
	return &framedInput{rule, line, more}
}

// framedCand is a framed input found on screen: its first row, the rule
// above it and the rule below its last row.
type framedCand struct {
	row, open, close int
	text             string
	empty            bool
}

// read finds the framed input nearest the bottom of the screen.
// Of candidates drawn one right under the other (a menu that opens
// under the input has its own selected row under the input's closing
// rule) the topmost is the input.
func (f *framedInput) read(lines []string, in *spec.Input) (framedCand, bool) {
	rows := make([]string, len(lines))
	dims := make([][]bool, len(lines))
	for i, l := range lines {
		r, d := dimMap(l)
		rows[i], dims[i] = strings.TrimRight(plainSpaces(r), " \t\r"), d
	}
	var found framedCand
	ok := false
	for i := len(rows) - 1; i >= 1; i-- {
		c, good := f.candidate(rows, dims, i, in)
		if !good {
			continue
		}
		if ok && c.close != found.open {
			break // not adjacent to the one below: that one stands
		}
		found, ok = c, true
		i = c.open // the next candidate up must close at this rule
	}
	if ok && !atBottom(rows, found) {
		return framedCand{}, false
	}
	return found, ok
}

// atBottom reports whether a framed block is the agent's editor and not a
// block of the same shape in chat text or in a dialog. The editor sits at
// the bottom: right above the status line (one non-blank row below its
// closing rule), or above the command or file menu it opened and then the
// status line. More than one row below is accepted only for a draft that
// opens such a menu: one starting with "/", or ending in an "@" token. A
// stale "rule / ❯ old msg / rule" with work or a prompt ("Allow? (y/n)")
// below it is not the input, and keys sent to it would land in the dialog.
func atBottom(rows []string, c framedCand) bool {
	below := 0
	for _, r := range rows[c.close+1:] {
		if strings.TrimSpace(r) != "" {
			below++
		}
	}
	if below <= 1 {
		return true
	}
	if strings.HasPrefix(c.text, "/") {
		return true
	}
	f := strings.Fields(c.text)
	return len(f) > 0 && strings.HasPrefix(f[len(f)-1], "@")
}

func (f *framedInput) candidate(rows []string, dims [][]bool, i int, in *spec.Input) (framedCand, bool) {
	m := f.line.FindStringSubmatchIndex(rows[i])
	if m == nil || !f.rule.MatchString(rows[i-1]) {
		return framedCand{}, false
	}
	c := framedCand{row: i, open: i - 1, close: -1}
	var parts []string
	if len(m) >= 4 && m[2] >= 0 && !allDim(rows[i], dims[i], m[2], m[3]) {
		parts = append(parts, strings.TrimSpace(rows[i][m[2]:m[3]]))
	}
	for j := i + 1; j < len(rows) && j <= i+maxFramedRows; j++ {
		if f.rule.MatchString(rows[j]) {
			c.close = j
			break
		}
		mm := f.more.FindStringSubmatch(rows[j])
		if mm == nil {
			return framedCand{}, false
		}
		parts = append(parts, strings.TrimRight(mm[1], " \t"))
	}
	if c.close < 0 {
		return framedCand{}, false
	}
	c.text = strings.TrimSpace(strings.Join(parts, "\n"))
	for _, e := range in.Empty {
		if ok, _ := regexp.MatchString(e, c.text); ok {
			c.text = ""
		}
	}
	return c, true
}
