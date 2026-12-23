package approval

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// ompColor plays OMP 19's form of a list and a text field back from its
// recordings: the list open, the text field empty and with words, and the
// Submit row with both answers folded.
type ompColor struct {
	panePlay
	at     int // 0 the list, 1 the text field, 2 Submit
	cursor int
	pick   int // -1 for none
	words  string
	folded func(words string) string // how Submit shows the words
	gone   bool
}

const ompTyped = "/Ship it — ñ 100%! (a|b)*"

func padded(row string) string { return row + strings.Repeat(" ", 99-len([]rune(row))) + "│" }

func newOMPColor(t *testing.T) *ompColor {
	c := &ompColor{pick: -1}
	open := recording(t, "omp/real-form-open")
	empty := recording(t, "omp/real-form-text-empty")
	typed := recording(t, "omp/real-form-text-typed")
	submit := recording(t, "omp/real-form-submit")
	rows := []string{"Red", "Green", "Blue"}
	pills := func(s string) string {
		var out []string
		for i, r := range rows {
			out = append(out, tickMark("✓ ", "", i == c.pick)+r)
		}
		return swapped(t, s, padded("│    Red   ✓ Green   Blue"), padded("│    "+strings.Join(out, "   ")))
	}
	c.draw = func() string {
		switch {
		case c.gone:
			return "\n done\n"
		case c.at == 0:
			s := open
			for i, r := range rows {
				from := padded("│ " + tickMark("❯ ", "  ", i == 0) + "○ " + r)
				s = swapped(t, s, from, padded("│ "+tickMark("❯ ", "  ", i == c.cursor)+tickMark("◉ ", "○ ", i == c.pick)+r))
			}
			if c.words != "" {
				s = swapped(t, s, padded("│ ○ Button text"), padded("│ ✓ Button text"))
				s = swapped(t, s, padded("│   type your answer"), padded("│   "+c.words))
			}
			return s
		case c.at == 1 && c.words == "":
			return pills(empty)
		case c.at == 1:
			return pills(swapped(t, typed, padded("│   │ "+ompTyped), padded("│   │ "+c.words)))
		}
		w := c.words
		if c.folded != nil {
			w = c.folded(w)
		}
		return pills(swapped(t, submit, padded("│   "+ompTyped), padded("│   "+w)))
	}
	c.key = func(literal bool, k string) {
		switch {
		case literal && c.at == 1:
			c.words += k
		case k == "Tab":
			c.at = min(c.at+1, 2)
		case k == "BTab":
			c.at = max(c.at-1, 0)
		case k == "Down" && c.at == 0:
			c.cursor++
		case k == "Up" && c.at == 0:
			c.cursor--
		case k == "Space" && c.at == 0:
			c.pick = c.cursor
		case k == "Enter" && c.at == 2:
			c.gone = true
		}
	}
	return c
}

func colorWords(words string) []AskAnswer {
	return []AskAnswer{colorPick("Green"), {Form: true, Prompt: "Button text", Text: words}}
}

func TestOMPFormTakesWords(t *testing.T) {
	fastAsk(t)
	for _, words := range []string{ompTyped, "two  spaces", "type your answer"} {
		c := newOMPColor(t)
		if err := answerPane(t, c, colorWords(words)); err != nil || !c.gone || c.words != words || c.pick != 1 {
			t.Fatalf("%q: %v, words %q, keys %q", words, err, c.words, c.calls)
		}
	}
}

// Whatever the desk does before any one key, no other words are ever
// submitted, and no key takes the desk's words out.
func TestOMPFormWordsProbe(t *testing.T) {
	fastAsk(t)
	c := newOMPColor(t)
	if err := answerPane(t, c, colorWords("two  spaces")); err != nil {
		t.Fatal(err)
	}
	total := len(c.calls)
	for name, desk := range map[string]func(c *ompColor){
		"words typed":  func(c *ompColor) { c.words += "x" },
		"another pick": func(c *ompColor) { c.pick = 0 },
		"another form": func(c *ompColor) {
			was := c.draw
			c.draw = func() string { return strings.ReplaceAll(was(), "Button text", "Title text") }
		},
	} {
		for n := range total {
			c := newOMPColor(t)
			c.desk = func(calls int) {
				if calls == n && !c.gone {
					desk(c)
					c.desk = nil
				}
			}
			err := answerPane(t, c, colorWords("two  spaces"))
			if (err == nil) != c.gone || c.gone && (c.words != "two  spaces" || c.pick != 1 || name == "another form") {
				t.Errorf("%s before key %d: %v, sent %v %q pick %d, keys %q", name, n+1, err, c.gone, c.words, c.pick, c.calls)
			}
			if c.pressed("C-u") || c.pressed("Escape") {
				t.Errorf("%s before key %d: keys %q", name, n+1, c.calls)
			}
		}
	}
	for name, folded := range map[string]func(string) string{
		"cut":            func(w string) string { return w[:len(w)-1] + "…" },
		"one space lost": func(w string) string { return strings.Replace(w, "  ", " ", 1) },
	} {
		c := newOMPColor(t)
		c.folded = folded
		if err := answerPane(t, c, colorWords("two  spaces")); c.gone || c.pressed("Enter") {
			t.Errorf("Submit with words %s: %v, keys %q", name, err, c.calls)
		}
	}
}

func TestOMPFormWordsStopWhenTheFormIsAskedAgain(t *testing.T) {
	fastAsk(t)
	for after := range 8 {
		c := newOMPColor(t)
		st := New(Config{Tmux: c, Pub: &fakePub{}})
		ctx := WithStillOpen(context.Background(), func() bool { return len(c.calls) < after })
		err := st.AnswerChoice(ctx, sess, colorWords("trace"))
		stopped(t, "asked again", &c.panePlay, err, "")
		if len(c.calls) != after || slices.ContainsFunc(c.calls, func(k []string) bool { return k[0] == "Enter" }) {
			t.Errorf("after %d keys: %q", after, c.calls)
		}
	}
}

// A draft of the desk's in the text field, one that starts with a space
// included, gets no words of ours, whenever it comes.
func TestOMPDraftIsNotTypedOnto(t *testing.T) {
	fastAsk(t)
	for _, draft := range []string{"my draft", " my draft"} {
		c := newOMPColor(t)
		c.words = draft
		if err := answerPane(t, c, colorWords("trace")); err == nil || len(c.calls) != 0 {
			t.Errorf("%q before any key: %v, keys %q", draft, err, c.calls)
		}
		for reads := 1; reads < 4; reads++ {
			c = newOMPColor(t)
			n := 0
			c.desk = func(int) {
				if c.at == 1 && c.words == "" {
					if n++; n == reads {
						c.words = draft
					}
				}
			}
			if err := answerPane(t, c, colorWords("trace")); c.pressed("trace") && c.words != "trace" && c.words != "trace"+draft && err == nil || c.gone && c.words != "trace" || strings.HasPrefix(c.words, draft+"t") {
				t.Errorf("%q at read %d of the field: %v, words %q, keys %q", draft, reads, err, c.words, c.calls)
			}
		}
	}
}

// A question left unanswered goes out only as its record starts it: a
// draft of the desk's in it stops the form before Enter.
func TestOMPKeptFieldGoesOutOnlyAsItStarted(t *testing.T) {
	fastAsk(t)
	kept := []AskAnswer{colorPick("Green"), {Form: true, Prompt: "Button text", Keep: true}}
	c := newOMPColor(t)
	c.words = "my draft"
	err := answerPane(t, c, kept)
	stopped(t, "a draft", &c.panePlay, err, keptHeld)
	if c.gone || len(c.calls) != 0 {
		t.Errorf("a draft: sent %v, keys %q", c.gone, c.calls)
	}
	kept[1].Default = []string{"my draft"}
	c = newOMPColor(t)
	c.words = "my draft"
	if err := answerPane(t, c, kept); err != nil || !c.gone {
		t.Errorf("its default: %v, keys %q", err, c.calls)
	}
	c = newOMPColor(t)
	if err := answerPane(t, c, kept); err == nil || c.gone {
		t.Errorf("its default taken out: %v, keys %q", err, c.calls)
	}
	kept[1].Default = nil
	for n := 1; ; n++ {
		c := newOMPColor(t)
		c.desk = func(calls int) {
			if calls == n && !c.gone {
				c.words = "my draft"
			}
		}
		err := answerPane(t, c, kept)
		if c.words == "" {
			break
		}
		if err == nil || c.gone {
			t.Errorf("a draft before key %d: %v, keys %q", n+1, err, c.calls)
		}
	}
}
