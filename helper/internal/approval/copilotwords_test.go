package approval

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

// copilotLevel plays Copilot CLI 1.0's form of one field with a list: the
// cursor on Info, on its Other row with the field open and empty, and with
// words in the field.
type copilotLevel struct {
	panePlay
	other, gone bool
	words       string
	taken       string
	drawn       func(row string) string // how the field draws its row
}

func newCopilotLevel(t *testing.T) *copilotLevel {
	c := &copilotLevel{}
	info := recording(t, "copilot/testdata/screens/real-ask-oneof-default")
	empty := recording(t, "copilot/testdata/screens/real-ask-other-selected")
	typed := recording(t, "copilot/testdata/screens/real-ask-other-typed")
	c.draw = func() string {
		switch {
		case c.gone:
			return " ● You chose " + c.taken + "\n\n ❯ \n"
		case !c.other:
			return info
		case c.words == "":
			return empty
		}
		row := "❯ " + c.words
		if c.drawn != nil {
			row = c.drawn(row)
		}
		return swapped(t, typed, "❯ trace please", strings.TrimRight(row, " "))
	}
	c.key = func(literal bool, k string) {
		switch {
		case c.gone:
		case literal && c.other:
			c.words += k
		case k == "Down":
			c.other = true
		case k == "Up":
			c.other = false
		case k == "Enter":
			c.gone, c.taken = true, "Info"
			if c.other {
				c.taken = c.words
			}
		}
	}
	return c
}

func levelAnswer(words string) []AskAnswer {
	return []AskAnswer{{Above: "level", Prompt: "Which log level should the app use?\nLog level for the app",
		Choices: []string{"Debug", "Info"}, Text: words}}
}

func answerPane(t *testing.T, p Tmux, answers []AskAnswer) error {
	t.Helper()
	return New(Config{Tmux: p, Pub: &fakePub{}}).AnswerChoice(context.Background(), sess, answers)
}

// An unchanged prompt can still offer different choices before the first key.
func TestCopilotOtherHoldsTheFixedChoices(t *testing.T) {
	fastAsk(t)
	for name, rows := range map[string]string{
		"reworded":  "   Production\n ❯ Info",
		"reordered": "   Info\n ❯ Debug",
		"missing":   " ❯ Info",
		"added":     "   Debug\n   Warn\n ❯ Info",
	} {
		c := newCopilotLevel(t)
		draw := c.draw
		c.draw = func() string {
			return strings.Replace(draw(), "   Debug\n ❯ Info", rows, 1)
		}
		err := answerPane(t, c, levelAnswer("trace"))
		stopped(t, name, &c.panePlay, err, choicesChanged)
		if len(c.calls) != 0 {
			t.Errorf("%s: keys %q", name, c.calls)
		}
	}
}

func TestCopilotOtherTakesWords(t *testing.T) {
	fastAsk(t)
	for _, words := range []string{"trace please", "two  spaces", "/quit; -x 100% ñ", "Type your answer", strings.Repeat("y", 76)} {
		c := newCopilotLevel(t)
		if err := answerPane(t, c, levelAnswer(words)); err != nil {
			t.Fatalf("%q: %v (keys %q)", words, err, c.calls)
		}
		if want := [][]string{{"Down"}, {words}, {"Enter"}}; !c.gone || c.taken != words || !reflect.DeepEqual(c.calls, want) {
			t.Fatalf("%q: taken %q, keys %q", words, c.taken, c.calls)
		}
	}
}

// A choice of a field with a description is found: the record has both.
func TestCopilotChoiceUnderADescription(t *testing.T) {
	fastAsk(t)
	c := newCopilotLevel(t)
	a := levelAnswer("")
	a[0].Labels, a[0].Picks = []string{"Info"}, []int{2}
	if err := answerPane(t, c, a); err != nil || c.taken != "Info" {
		t.Fatalf("%v, taken %q", err, c.taken)
	}
	a[0].Prompt = "Which log level should the app use?\nLog level for the tests"
	c = newCopilotLevel(t)
	if err := answerPane(t, c, a); err == nil || len(c.calls) != 0 {
		t.Fatalf("another description: %v, keys %q", err, c.calls)
	}
}

func TestCopilotWordsRefusedBeforeAnyKey(t *testing.T) {
	fastAsk(t)
	for name, a := range map[string][]AskAnswer{
		"too long":   levelAnswer(strings.Repeat("y", 77)),
		"line break": levelAnswer("a\nb"),
		"edge space": levelAnswer(" a"),
	} {
		c := newCopilotLevel(t)
		err := answerPane(t, c, a)
		stopped(t, name, &c.panePlay, err, "")
		if len(c.calls) != 0 {
			t.Errorf("%s: keys %q", name, c.calls)
		}
	}
}

// What can go wrong at the terminal while words are typed: Enter goes to
// none of it, no key empties a field, and words go into no other dialog.
func TestCopilotWordsProbe(t *testing.T) {
	fastAsk(t)
	other := func(c *copilotLevel) { // the same form about something else
		was := c.draw
		c.draw = func() string {
			return strings.Replace(was(), "Which log level should the app use?", "Which log level should the tests use?", 1)
		}
	}
	for _, p := range []struct {
		name  string
		why   string
		words bool // the words went out
		play  func(c *copilotLevel)
	}{
		{"another question after the first key", "", false, func(c *copilotLevel) {
			c.desk = func(n int) {
				if n == 1 {
					other(c)
					c.desk = nil
				}
			}
		}},
		{"another question after the words", fieldOther, true, func(c *copilotLevel) {
			c.desk = func(n int) {
				if n == 2 {
					other(c)
					c.desk = nil
				}
			}
		}},
		{"the dialog closed after the first key", "", false, func(c *copilotLevel) {
			c.desk = func(n int) { c.gone = c.gone || n == 1 }
		}},
		{"desk words in the field", fieldHeld, false, func(c *copilotLevel) { c.words = "mine" }},
		{"desk words typed after ours", fieldOther, true, func(c *copilotLevel) {
			c.desk = func(n int) {
				if n == 2 {
					c.words += "x"
					c.desk = nil
				}
			}
		}},
		{"a space of ours lost", fieldOther, true, func(c *copilotLevel) {
			c.drawn = func(row string) string { return strings.Replace(row, "  ", " ", 1) }
		}},
		{"cut", fieldOther, true, func(c *copilotLevel) { c.drawn = func(row string) string { return row[:len(row)-1] + "…" } }},
		{"a second row", fieldOther, true, func(c *copilotLevel) { c.drawn = func(row string) string { return row + "\n  more" } }},
		{"the cursor moved off the row", fieldOther, true, func(c *copilotLevel) {
			c.desk = func(n int) { c.other = c.other && n != 2 }
		}},
	} {
		c := newCopilotLevel(t)
		p.play(c)
		err := answerPane(t, c, levelAnswer("two  spaces"))
		stopped(t, p.name, &c.panePlay, err, p.why)
		if c.pressed("Enter") || c.pressed("C-u") || c.pressed("BSpace") || c.pressed("two  spaces") != p.words {
			t.Errorf("%s: keys %q", p.name, c.calls)
		}
	}
}

// The same question asked again is not the one answered: once the record
// says it closed, no key goes to the dialog that reads the same.
func TestCopilotWordsStopWhenTheQuestionIsAskedAgain(t *testing.T) {
	fastAsk(t)
	for after := 0; after < 3; after++ {
		c := newCopilotLevel(t)
		st := New(Config{Tmux: c, Pub: &fakePub{}})
		ctx := WithStillOpen(context.Background(), func() bool { return len(c.calls) < after })
		err := st.AnswerChoice(ctx, sess, levelAnswer("trace"))
		stopped(t, "asked again", &c.panePlay, err, notOpen)
		if len(c.calls) != after || c.gone {
			t.Errorf("after %d keys: %q", after, c.calls)
		}
	}
}

// The recorded form, its yes or no and its typed field.
func copilotForm(t *testing.T) (*pickPlay, *string, []AskAnswer) {
	words := new(string)
	p := copilotPlatforms(t, true)
	empty := recording(t, "copilot/testdata/screens/real-ask-batch-text")
	typed := recording(t, "copilot/testdata/screens/real-ask-batch-text-typed")
	typing := func() bool { return !p.gone && p.at == 1 }
	const strip, cut = "  Platforms   Caching  [Project name]", "  Caching  [Project name]"
	empty, typed = swapped(t, empty, strip, cut), swapped(t, typed, strip, cut)
	p.pages[0].screen = swapped(t, p.pages[0].screen, " [Caching]  Platforms", " [Caching]  Project name")
	p.pages[1] = pickPage{screen: empty}
	p.draw = func() string {
		if typing() && *words != "" {
			return swapped(t, typed, "❯ demo-app", "❯ "+*words)
		}
		return p.shown()
	}
	p.key = func(literal bool, k string) {
		switch {
		case typing() && literal:
			*words += k
		case typing():
			p.gone = k == "Enter"
		default:
			p.take(literal, k)
		}
	}
	return p, words, []AskAnswer{only(t, "copilot").answers[0], {Above: "Project name", Prompt: "Project name", Text: "demo  app"}}
}

func TestCopilotFormTakesWordsInItsTypedField(t *testing.T) {
	fastAsk(t)
	p, words, answers := copilotForm(t)
	if err := answerPane(t, p, answers); err != nil || !p.gone || *words != "demo  app" || !p.ticks[0][1] {
		t.Fatalf("%v, words %q, keys %q", err, *words, p.calls)
	}
	total := len(p.calls)
	for n := 0; n <= total; n++ {
		p, words, answers = copilotForm(t)
		p.desk = func(calls int) {
			if calls == n && !p.gone {
				*words += "x"
				p.desk = nil
			}
		}
		err := answerPane(t, p, answers)
		if n < total && (err == nil || p.gone) {
			t.Errorf("a desk word before key %d: %v, words %q, keys %q", n+1, err, *words, p.calls)
		}
	}
}

// What the dialog cannot be seen to take is refused whole, before the
// first field of the form gets a key: words for a list, and several picks
// in a field that is not the last.
func TestCopilotFormRefusesWhatWasNotRecorded(t *testing.T) {
	fastAsk(t)
	p, _, answers := copilotForm(t)
	answers[0].Labels, answers[0].Picks, answers[0].Text = nil, nil, "Maybe"
	if err := answerPane(t, p, answers); err == nil || len(p.calls) != 0 {
		t.Errorf("words for a list: %v, keys %q", err, p.calls)
	}
	s := swapped(t, recording(t, "copilot/real-ask-batch-multi"), " [Platforms]  Caching   Project name", " [Platforms]  Project name")
	q := &panePlay{draw: func() string { return s }, key: func(bool, string) {}}
	several := only(t, "copilot").answers[1]
	several.Prompt = "Platforms\n\nPlease fill in the project details."
	err := answerPane(t, q, []AskAnswer{several, answers[1]})
	stopped(t, "several first", q, err, severalUnread)
	if len(q.calls) != 0 {
		t.Errorf("several first: keys %q", q.calls)
	}
}

// The next field belongs to the form answered: one of another form that
// reads the same takes neither words nor Enter.
func TestCopilotFieldOfAnotherFormGetsNoWords(t *testing.T) {
	fastAsk(t)
	for name, pair := range map[string][2]string{
		"another message": {"Please fill in the project details.", "Production migration"},
		"another field":   {"  Caching  [Project name]", "  Delete everything  [Project name]"},
		"one field more":  {"  Caching  [Project name]", "  Caching  [Project name]  Sure"},
	} {
		p, words, answers := copilotForm(t)
		was := p.draw
		p.draw = func() string {
			if s := was(); p.at == 1 && !p.gone {
				return swapped(t, s, pair[0], pair[1])
			}
			return was()
		}
		err := answerPane(t, p, answers)
		if err == nil || *words != "" || p.gone {
			t.Errorf("%s: %v, words %q, keys %q", name, err, *words, p.calls)
		}
	}
	p, _, answers := copilotForm(t)
	answers[1].Above = "Owner"
	if err := answerPane(t, p, answers); err == nil || len(p.calls) != 0 {
		t.Errorf("the record's fields differ: %v, keys %q", err, p.calls)
	}
}

// A row that shows a space at its end is not the empty field recorded, nor
// our words.
func TestCopilotPlaceholderWithASpaceIsNotEmpty(t *testing.T) {
	fastAsk(t)
	c := newCopilotLevel(t)
	was := c.draw
	c.draw = func() string {
		return strings.Replace(was(), "❯ Type your answer...\n", "❯ Type your answer... \n", 1)
	}
	if err := answerPane(t, c, levelAnswer("trace")); err == nil || c.words != "" || c.gone {
		t.Errorf("%v, words %q", err, c.words)
	}
	c = newCopilotLevel(t)
	c.drawn = nil
	was2 := c.draw
	c.draw = func() string { return strings.Replace(was2(), "❯ trace\n", "❯ trace \n", 1) }
	if err := answerPane(t, c, levelAnswer("trace")); err == nil || c.gone {
		t.Errorf("a space after ours: %v, keys %q", err, c.calls)
	}
	c = newCopilotLevel(t)
	if err := answerPane(t, c, levelAnswer("Type your answer...")); err == nil || len(c.calls) != 0 {
		t.Errorf("the placeholder's own words: %v, keys %q", err, c.calls)
	}
}
