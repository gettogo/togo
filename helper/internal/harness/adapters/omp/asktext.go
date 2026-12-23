package omp

import (
	"slices"
	"strconv"
	"strings"

	"github.com/gettogo/togo/helper/internal/harness"
)

// maxAbove is how much text above a question its record holds, in runes:
// the length the engine sends of one.
const maxAbove = 4 * harness.MaxTitle

// formText collects what an ask's form says outside its questions. omp
// draws it above the question that follows (detect/testdata/omp/v19/
// fields-open.txt, text-open.txt), so it becomes that question's header.
// Text below the last question or inside one has no place in the record,
// and an element no recording shows may draw anything: lost is set, and
// the form is answered at the terminal.
type formText struct {
	b    strings.Builder
	lost bool
	// quiet and strange count the open elements whose words are left out
	// and those no recording shows; lists holds each open list's next number,
	// 0 for bullets.
	quiet, strange int
	lists          []int
}

var (
	textBlocks = []string{"form", "html", "body", "div", "p", "h1", "h2", "h3", "h4", "h5", "h6", "br", "ul", "ol", "li"}
	textInline = []string{"b", "strong", "em", "i", "code", "a", "span"}
	// A button's words are not collected: omp draws a Submit row of its
	// own, and words it drew besides would stop the answer on the screen.
	textQuiet = []string{"style", "script", "button"}
	// textFields are the elements formQuestions reads itself.
	textFields = []string{"fieldset", "legend", "label", "input", "textarea", "select", "option", "optgroup"}
)

func (x *formText) open(name string) {
	switch {
	case slices.Contains(textBlocks, name):
		x.b.WriteString("\n")
		switch name {
		case "ul":
			x.lists = append(x.lists, 0)
		case "ol":
			x.lists = append(x.lists, 1)
		case "li":
			mark := "• "
			if n := len(x.lists) - 1; n >= 0 && x.lists[n] > 0 {
				mark = strconv.Itoa(x.lists[n]) + ". "
				x.lists[n]++
			}
			x.b.WriteString(mark)
		}
	case slices.Contains(textQuiet, name):
		x.quiet++
	case name == "img":
		x.lost = true
	case !slices.Contains(textInline, name) && !slices.Contains(textFields, name):
		x.strange++
	}
}

func (x *formText) close(name string) {
	switch {
	case slices.Contains(textBlocks, name):
		x.b.WriteString("\n")
		if n := len(x.lists); n > 0 && (name == "ul" || name == "ol") {
			x.lists = x.lists[:n-1]
		}
	case slices.Contains(textQuiet, name):
		x.quiet--
	case name != "img" && !slices.Contains(textInline, name) && !slices.Contains(textFields, name):
		x.strange--
	}
}

// add takes text outside every question; inside says it is in a fieldset.
func (x *formText) add(s string, inside bool) {
	if x.quiet > 0 {
		return
	}
	if strings.TrimSpace(s) != "" && (inside || x.strange > 0) {
		x.lost = true
		return
	}
	// A line break in the source is a space.
	x.b.WriteString(strings.NewReplacer("\n", " ", "\r", " ").Replace(s))
}

// take is the text since the last question, a line for each paragraph.
func (x *formText) take() string {
	var lines []string
	for _, l := range strings.Split(x.b.String(), "\n") {
		if l = strings.Join(strings.Fields(l), " "); l != "" {
			lines = append(lines, l)
		}
	}
	x.b.Reset()
	all := strings.Join(lines, "\n")
	cut := truncate(all, maxAbove)
	x.lost = x.lost || cut != all
	return cut
}
