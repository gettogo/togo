package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
)

// clippedAfter is the region question's dialog from the line after the one
// that ends in text down, as a short pane leaves it.
func clippedAfter(t *testing.T, text string) string {
	t.Helper()
	_, rest, ok := strings.Cut(deskScreen(t, "question-region"), text+"\n")
	if !ok {
		t.Fatalf("the capture has no line %q", text)
	}
	return rest
}

// A row numbered below 1 is no choice, wherever it comes from.
func TestClippedDialogWithARowZero(t *testing.T) {
	t.Parallel()
	d := newDeskPanes(t)
	first, answered, second := deskQuestions(t)
	d.feedAll(deskAsks, append(append(first, answered...), second...))
	rows := strings.TrimPrefix(clippedAfter(t, "Which region?"), "  ┃\n")
	if !strings.HasPrefix(rows, "  ┃  1. North") {
		t.Fatalf("clipped wrongly:\n%s", rows)
	}
	p, ok := detect.Detect("  ┃  0. Extra\n" + rows)
	if !ok {
		t.Fatal("the dialog no longer holds typing back")
	}
	if d.e.QuestionDialog(deskAsks, p) {
		t.Fatal("a dialog with a row 0 was taken for the question")
	}
}

// Whatever rows a dialog names, none is looked up outside the choices.
func TestDialogRowsOutsideTheChoices(t *testing.T) {
	t.Parallel()
	q := harness.QuestionBody{Questions: []harness.Question{{Prompt: "Which?",
		Options: []harness.Choice{{Label: "A"}, {Label: "B"}}}}}
	red := newDeskPanes(t).e.red
	row := func(n int, text string) wire.FormRow { return wire.FormRow{N: n, Text: text} }
	for _, rows := range [][]wire.FormRow{
		nil, {row(0, "A"), row(1, "A"), row(2, "B")}, {row(-1, "A"), row(2, "B")}, {row(3, "A"), row(2, "B")}, {row(3, "C")}, {row(0, "A")},
	} {
		for _, whole := range []bool{false, true} {
			if drawsForm(red, q, &wire.FormDialog{Question: "Which?", Whole: whole, Rows: rows}) {
				t.Errorf("rows %+v (whole %v) taken for the question", rows, whole)
			}
		}
	}
	if !drawsForm(red, q, &wire.FormDialog{Rows: []wire.FormRow{row(2, "B")}}) {
		t.Error("the last choice alone is not the end of the question")
	}
}

// Cut off down to its own-answer row, the dialog is still the one open
// question, whichever is read first, and the answer goes to the question.
func TestDialogClippedToItsOwnAnswerRow(t *testing.T) {
	t.Parallel()
	for _, order := range []string{"server first", "screen first"} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			d := newDeskPanes(t)
			first, answered, second := deskQuestions(t)
			d.feedAll(deskAsks, append(first, answered...))
			screen := clippedAfter(t, "South side")
			if order == "screen first" {
				d.look(deskAsks, screen)
				d.feedAll(deskAsks, second)
			} else {
				d.feedAll(deskAsks, second)
				d.look(deskAsks, screen)
			}
			waitFor(t, func() bool {
				p := d.store.Pending(deskAsks)
				return len(p) == 1 && p[0].Source == wire.SourceAsk
			})
			card := d.cards(deskAsks, "Which region?")[0]
			if !d.answer(card.RequestID, "option:2") {
				t.Fatal("the question took no answer")
			}
			waitFor(t, func() bool { return len(d.calls.list()) == 1 })
			if c := d.calls.list()[0]; !strings.HasPrefix(c.Target, "frm_29dcaec87001") || len(d.typed()) != 0 {
				t.Fatalf("answered %+v, keys %q", c, d.typed())
			}
		})
	}
}

// Which question a cut-off dialog is cannot be told with two open, nor
// when its last row has another number: its request stays, takes no
// answer, and the questions keep their own.
func TestClippedDialogThatCouldBeAnotherQuestion(t *testing.T) {
	t.Parallel()
	own := clippedAfter(t, "South side")
	for name, tc := range map[string]struct {
		screen string
		both   bool
		asks   int
	}{
		"two questions, own row":  {own, true, 2},
		"two questions, all rows": {clippedAfter(t, "Which region?"), true, 2},
		"another last row":        {strings.Replace(own, "3. Type", "4. Type", 1), false, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDeskPanes(t)
			first, answered, second := deskQuestions(t)
			d.feedAll(deskAsks, first)
			if !tc.both {
				d.feedAll(deskAsks, answered)
			}
			d.feedAll(deskAsks, second)
			d.look(deskAsks, tc.screen)
			count := func() (asks int, drawn []string) {
				for _, a := range d.store.Pending(deskAsks) {
					if a.Source == wire.SourceAsk {
						asks++
					} else {
						drawn = append(drawn, a.RequestID)
					}
				}
				return asks, drawn
			}
			waitFor(t, func() bool { asks, drawn := count(); return asks == tc.asks && len(drawn) == 1 })
			time.Sleep(settled)
			asks, drawn := count()
			if asks != tc.asks || len(drawn) != 1 {
				t.Fatalf("%d offers and screen requests %q", asks, drawn)
			}
			if d.answer(drawn[0], "option:1") || len(d.typed()) != 0 || len(d.calls.list()) != 0 {
				t.Fatalf("the cut-off dialog took an answer: %q %+v", d.typed(), d.calls.list())
			}
		})
	}
}

// A check mark can be the choice's own text, at the end of its label or
// its description, or the dialog's mark of a picked row. Only the
// question that has it, or whose picked row it marks, is the dialog's.
func TestDialogChoicesWithACheckMark(t *testing.T) {
	t.Parallel()
	region := deskScreen(t, "question-region")
	for name, tc := range map[string]struct {
		api, screen [2]string // South's words, as recorded and replaced
		paired      bool
	}{
		"in the description":      {[2]string{"South side", "South side ✓"}, [2]string{"South side", "South side ✓"}, true},
		"in the label":            {[2]string{`"label":"South"`, `"label":"South ✓"`}, [2]string{"2. South", "2. South ✓"}, true},
		"the dialog's own":        {[2]string{}, [2]string{"2. South", "2. South✓"}, true},
		"only on screen":          {[2]string{}, [2]string{"South side", "South side ✓"}, false},
		"only in the description": {[2]string{"South side", "South side ✓"}, [2]string{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDeskPanes(t)
			first, answered, second := deskQuestions(t)
			d.feedAll(deskAsks, append(first, answered...))
			for _, raw := range second {
				text := string(raw)
				if tc.api[0] != "" {
					text = strings.ReplaceAll(text, tc.api[0], tc.api[1])
				}
				d.feed(deskAsks, []byte(text))
			}
			screen := region
			if tc.screen[0] != "" {
				screen = strings.Replace(region, tc.screen[0], tc.screen[1], 1)
			}
			p, ok := detect.Detect(screen)
			if !ok || p.Form == nil {
				t.Fatal("not read as the question dialog")
			}
			if got := d.e.QuestionDialog(deskAsks, p); got != tc.paired {
				t.Fatalf("paired %v, want %v; rows %+v", got, tc.paired, p.Form.Rows)
			}
		})
	}
}
