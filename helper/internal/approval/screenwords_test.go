package approval

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

func fastKeys(t *testing.T) {
	sel, con, poll := answerSelect, answerConfirm, answerPoll
	answerSelect, answerConfirm, answerPoll = 60*time.Millisecond, 60*time.Millisecond, time.Millisecond
	t.Cleanup(func() { answerSelect, answerConfirm, answerPoll = sel, con, poll })
}

// ampAsk plays Amp's approval back: the box, its cursor on Reject with
// feedback, and the box for the feedback, empty and with words.
type ampAsk struct {
	panePlay
	cursor int
	opened bool
	gone   bool
	words  string
	drawn  func(row string) string
}

func newAmpAsk(t *testing.T) *ampAsk {
	c := &ampAsk{}
	ask := recording(t, "amp/testdata/screens/real-perm-80")
	empty := recording(t, "amp/testdata/screens/real-reject-feedback")
	typed := recording(t, "amp/testdata/screens/real-reject-feedback-typed")
	rows := []string{"Allow Once", "Reject with feedback"}
	c.draw = func() string {
		switch {
		case c.gone:
			return "\n Rejected.\n"
		case !c.opened:
			return cursorOn(ask, "‣ ", rows, rows[c.cursor])
		case c.words == "":
			return empty
		}
		const was = "│ >  use echo hi instead"
		row := "│ >  " + c.words
		if c.drawn != nil {
			row = c.drawn(row)
		}
		pad := max(0, len([]rune(was))-len([]rune(row)))
		cut := strings.Repeat(" ", max(0, len([]rune(row))-len([]rune(was))))
		return swapped(t, typed, was+cut, row+strings.Repeat(" ", pad))
	}
	c.key = func(literal bool, k string) {
		switch {
		case c.gone:
		case literal && c.opened:
			c.words += k
		case k == "Down" && !c.opened:
			c.cursor = 1
		case k == "Enter" && !c.opened:
			c.opened, c.gone = c.cursor == 1, c.cursor == 0
		case k == "Enter":
			c.gone = true
		}
	}
	return c
}

// ask opens the approval for what p shows.
func ask(t *testing.T, p *panePlay) (*Store, wire.Approval) {
	t.Helper()
	d, ok := detect.Detect(p.draw())
	if !ok {
		t.Fatal("no prompt on the recording")
	}
	st := New(Config{Tmux: p, Pub: &fakePub{}})
	st.PromptSeen(context.Background(), typedSession, d)
	open := st.Pending(typedSession)
	if len(open) != 1 {
		t.Fatalf("%d approvals open", len(open))
	}
	return st, open[0]
}

func TestAmpFeedbackTakesWords(t *testing.T) {
	fastKeys(t)
	for _, words := range []string{"use echo hi instead", "two  spaces", "/x; 100% ñ"} {
		c := newAmpAsk(t)
		st, a := ask(t, &c.panePlay)
		if !a.AllowText {
			t.Fatal("the request takes no words")
		}
		if err := st.Answer(context.Background(), a.RequestID, "text:"+words, wire.ByPhone); err != nil {
			t.Fatalf("%q: %v, keys %q", words, err, c.calls)
		}
		if want := [][]string{{"Down"}, {"Enter"}, {words}, {"Enter"}}; !c.gone || c.words != words || !reflect.DeepEqual(c.calls, want) {
			t.Fatalf("%q: words %q, keys %q", words, c.words, c.calls)
		}
	}
}

// Even opening the feedback box would send keys to the terminal. Save
// the mark before the first move, just as for a numbered choice.
func TestAmpFeedbackSendsNoKeyWhenTheMarkCannotBeSaved(t *testing.T) {
	fastKeys(t)
	c := newAmpAsk(t)
	p, ok := detect.Detect(c.draw())
	if !ok {
		t.Fatal("no Amp prompt")
	}
	st := New(Config{Tmux: &c.panePlay, Pub: &fakePub{}, Path: keptPath(t)})
	defer st.Flush()
	a := openScreenEntry(t, st, typedSession, p).a
	st.Flush()
	st.saver.write = func(string, []byte) error { return errors.New("disk full") }
	err := st.Answer(t.Context(), a.RequestID, "text:use echo hi instead", wire.ByPhone)
	if err == nil || err.Error() != "Could not save the question before answering. Nothing was typed" || len(c.calls) != 0 {
		t.Fatalf("answer: %v, keys %q", err, c.calls)
	}
}

func TestAmpFeedbackRequiresOneWholeCommand(t *testing.T) {
	fastKeys(t)
	const quoted = "`echo hello-from-amp`"
	for _, tc := range []struct{ name, from, to string }{
		{"prefix", "│   echo hello-from-amp", "│   echo hello         "},
		{"different spacing", quoted, "`echo  hello-from-amp`"},
		{"two commands", quoted, quoted + " and `pwd`"},
		{"twice", quoted, quoted + " then " + quoted},
		{"no closing mark", quoted, "`echo hello-from-amp"},
		{"prose", quoted, "echo hello-from-amp"},
		{"not the user message", "┃ Run the shell", "  Run the shell"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newAmpAsk(t)
			draw := c.draw
			c.draw = func() string { return swapped(t, draw(), tc.from, tc.to) }
			st, a := ask(t, &c.panePlay)
			err := st.Answer(context.Background(), a.RequestID, "text:skip", wire.ByPhone)
			if err == nil || len(c.calls) != 0 || a.AllowText {
				t.Fatalf("answer %v, allows words %v, keys %q", err, a.AllowText, c.calls)
			}
		})
	}
}

func TestAmpFeedbackProbe(t *testing.T) {
	fastKeys(t)
	at := func(n int, do func(c *ampAsk)) func(*ampAsk) {
		return func(c *ampAsk) {
			c.desk = func(calls int) {
				if calls == n {
					do(c)
					c.desk = nil
				}
			}
		}
	}
	other := func(c *ampAsk) { // the next request, drawn in the same box
		was := c.draw
		c.opened, c.cursor = false, 1
		c.draw = func() string { return strings.ReplaceAll(was(), "echo hello-from-amp", "rm -rf build") }
	}
	for _, p := range []struct {
		name string
		keys int // key calls that went out
		play func(*ampAsk)
	}{
		{"another request before any key", 0, at(0, other)},
		{"another request after the first key", 1, at(1, other)},
		{"another request after the box was asked for", 2, at(2, other)},
		{"another request after the words", 3, at(3, other)},
		{"another command above the open box", 2, at(2, func(c *ampAsk) {
			was := c.draw
			c.draw = func() string { return strings.ReplaceAll(was(), "echo hello-from-amp", "rm -rf build") }
		})},
		{"another command above the words", 3, at(3, func(c *ampAsk) {
			was := c.draw
			c.draw = func() string { return strings.ReplaceAll(was(), "echo hello-from-amp", "rm -rf build") }
		})},
		{"second command revealed above the open box", 2, at(2, func(c *ampAsk) {
			was := c.draw
			c.draw = func() string {
				return swapped(t, was(), "┃ Run the shell", "┃ First run `pwd`\n ┃ Run the shell")
			}
		})},
		{"closed at the desk", 2, at(2, func(c *ampAsk) { c.gone = true })},
		{"desk words in the box", 2, at(2, func(c *ampAsk) { c.words = "mine" })},
		{"a desk word after ours", 3, at(3, func(c *ampAsk) { c.words += "x" })},
		{"a space of ours lost", 3, func(c *ampAsk) {
			c.drawn = func(r string) string { return strings.Replace(r, "two  ", "two ", 1) }
		}},
		{"cut", 3, func(c *ampAsk) { c.drawn = func(r string) string { return r[:len(r)-1] + "…" } }},
	} {
		c := newAmpAsk(t)
		st, a := ask(t, &c.panePlay)
		p.play(c)
		err := st.Answer(context.Background(), a.RequestID, "text:two  spaces", wire.ByPhone)
		if err == nil || len(c.calls) != p.keys || c.pressed("C-u") {
			t.Errorf("%s: %v, keys %q", p.name, err, c.calls)
		}
		before := len(c.calls)
		if before > 0 { // a doubt: nothing more is typed for it
			_ = st.Answer(context.Background(), a.RequestID, "deny", wire.ByPhone)
		}
		if len(c.calls) != before {
			t.Errorf("%s: typed again, keys %q", p.name, c.calls)
		}
	}
	c := newAmpAsk(t)
	typed := recording(t, "amp/testdata/screens/real-reject-feedback-typed")
	row := "│ >  use echo hi instead"
	second := swapped(t, typed, "\n│                                                                              │\n╰──────────────────────────────────────────────────",
		"\n│    and more                                                                  │\n╰──────────────────────────────────────────────────")
	if _, ok := ampBox(second); ok || !strings.Contains(second, row) {
		t.Error("a box of two rows was read as one")
	}
	st, a := ask(t, &c.panePlay)
	if err := st.Answer(context.Background(), a.RequestID, "text:"+strings.Repeat("y", 73), wire.ByPhone); err == nil || len(c.calls) != 0 {
		t.Errorf("too long: %v, keys %q", err, c.calls)
	}
}

// The box is read only as recorded: marked, closed, and the only one.
func TestAmpBoxIsReadOnlyAsRecorded(t *testing.T) {
	empty := recording(t, "amp/testdata/screens/real-reject-feedback")
	typed := recording(t, "amp/testdata/screens/real-reject-feedback-typed")
	if got, ok := ampBox(empty); !ok || got != "" {
		t.Fatalf("empty: %q, %v", got, ok)
	}
	row := "│ >" + strings.Repeat(" ", 76) + "│"
	for name, s := range map[string]string{
		"no mark":                     swapped(t, empty, row, "│"+strings.Repeat(" ", 78)+"│"),
		"only the closing edge":       swapped(t, empty, row, strings.Repeat(" ", 79)+"│"),
		"no closing edge":             swapped(t, empty, row, "│ >"),
		"a stale box above the words": empty + "\n" + typed,
		"a stale box under the words": typed + "\n" + empty,
	} {
		if got, ok := ampBox(s); ok {
			t.Errorf("%s: read as %q", name, got)
		}
	}
}

// A dialog whose field was not recorded with words offers none, so a phone
// draws no field for them: Kimi's feedback rows, Goose's line field.
func TestRequestsOfferWordsOnlyWhereTheyAreTyped(t *testing.T) {
	for name, want := range map[string]bool{
		"amp/real-approval-80": true, "amp/real-approval-47": true, "goose/real-elicit-text": false,
		"goose/real-elicit-options": false, "kimi/real-run-command": false, "kimi/real-plan-review": false,
		"cursor/real-ask-single": false, "vibe/real-permission-80": false,
	} {
		s := recording(t, name)
		_, a := ask(t, &panePlay{draw: func() string { return s }})
		if a.AllowText != want {
			t.Errorf("%s: takes words %v", name, a.AllowText)
		}
	}
}

// Crush's yes/no shows no highlight: the card says so, and neither answer
// types a key.
func TestCrushYesNoIsAnsweredInTheTerminal(t *testing.T) {
	fastKeys(t)
	fastAsk(t)
	s := recording(t, "crush/real-ask-yes-no")
	for _, agent := range []string{"crush", "shell"} {
		p := &agentPane{panePlay{draw: func() string { return s }, key: func(bool, string) {}}, agent}
		d, _ := detect.Detect(s)
		st := New(Config{Tmux: p, Pub: &fakePub{}})
		st.PromptSeen(context.Background(), typedSession, d)
		a := st.Pending(typedSession)[0]
		if agent == "crush" && (a.Answerable == nil || *a.Answerable) {
			t.Error("the card can be answered")
		}
		for _, raw := range []string{"option:1", "option:2"} {
			if err := st.Answer(context.Background(), a.RequestID, raw, wire.ByPhone); err == nil || len(p.calls) != 0 {
				t.Errorf("%s %s: %v, keys %q", agent, raw, err, p.calls)
			}
		}
	}
}
