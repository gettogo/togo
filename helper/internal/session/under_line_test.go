package session

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// typedScreen is a screen with a reply typed into an agent's input, and
// the screen before it.
type typedScreen struct{ name, agent, text, before, after string }

// typedScreensOfEveryAgent returns the sixteen agents' idle screens with
// an ordinary reply typed, and the recorded pairs in testdata/typed.
func typedScreensOfEveryAgent(t *testing.T) []typedScreen {
	t.Helper()
	var out []typedScreen
	for _, c := range agentInputs {
		before, after, _ := agentTyped(t, c)
		out = append(out, typedScreen{c.agent + "-idle", c.agent, replyText, before, after})
	}
	fourteen := numbered(14, "line %d of a long pasted reply")
	two := "first line of the reply\nsecond line of the reply"
	for _, tc := range []struct{ agent, screens, text string }{
		{"claude", "claude-long", longLine},
		{"claude", "claude-fold", fourteen},
		{"omp", "omp-long", longLine},
		{"omp", "omp-two", two},
		{"omp", "omp-fold", fourteen},
		{"amp", "amp-fold", fourteen},
		{"vibe", "vibe-fold", fourteen},
		{"goose", "goose-two", two},
		{"cline", "cline-long", longLine},
	} {
		before, after := typedScreens(t, tc.screens)
		out = append(out, typedScreen{tc.screens, tc.agent, tc.text, before, after})
	}
	return out
}

// Under the typed text, anything but what stood under the live line
// before typing holds Enter. On every agent's typed screen, one row under
// the line is inserted, removed, swapped or altered, a few hundred times
// with a fixed seed, from rows that look like the screen's own: its
// words, its footer's words, prompt marks, buttons, indented
// continuations. Each such screen gets no Enter; the untouched one does.
func TestUnderTheLineOnlyWhatStoodThere(t *testing.T) {
	for _, sc := range typedScreensOfEveryAgent(t) {
		t.Run(sc.name, func(t *testing.T) {
			c := NewTypedCheck(sc.agent, sc.before, sc.text)
			if err := c.Verify(sc.after); err != nil {
				t.Fatalf("the recorded screen gets no Enter: %v", err)
			}
			at, _ := c.Where(sc.after)
			lines := strings.Split(verifyCSI.ReplaceAllString(sc.after, ""), "\n")
			rng := rand.New(rand.NewPCG(74, uint64(len(sc.name))))
			last := typedLines(sc.text)
			tried := 0
			for n := 0; tried < 300 && n < 3000; n++ {
				mutated, what := mutateUnder(rng, lines, at, sc.text)
				if mutated == nil || sameUnder(sc.agent, lines, mutated, at) || holdsText(mutated[at+1:], last) {
					continue // the screen still reads as recorded under the line
				}
				tried++
				if err := NewTypedCheck(sc.agent, sc.before, sc.text).Verify(strings.Join(mutated, "\n")); err == nil {
					t.Fatalf("Enter after %s:\n%s", what, strings.Join(mutated[at:], "\n"))
				}
			}
			if tried < 100 {
				t.Fatalf("only %d changes tried", tried)
			}
		})
	}
}

// mutateUnder changes one row under row at of lines: inserts one, removes
// one, swaps two, or alters one.
func mutateUnder(rng *rand.Rand, lines []string, at int, text string) ([]string, string) {
	under := len(lines) - at - 1
	pick := func() int { return at + 1 + rng.IntN(max(under, 1)) }
	out := slices.Clone(lines)
	switch op := rng.IntN(4); {
	case op == 0 || under == 0:
		i := at + 1 + rng.IntN(under+1)
		row := fakeRow(rng, lines, at)
		return slices.Insert(out, i, row), fmt.Sprintf("inserting %q at %d", row, i)
	case op == 1:
		i := pick()
		return slices.Delete(out, i, i+1), fmt.Sprintf("removing row %d", i)
	case op == 2:
		i, j := pick(), pick()
		out[i], out[j] = out[j], out[i]
		return out, fmt.Sprintf("swapping rows %d and %d", i, j)
	default:
		i := pick()
		words := strings.Fields(out[i])
		switch {
		case len(words) > 0 && rng.IntN(2) == 0:
			words[rng.IntN(len(words))] = someWord(rng, lines)
			out[i] = strings.Repeat(" ", rng.IntN(3)) + strings.Join(words, " ")
		default:
			out[i] = strings.TrimRight(out[i], " ") + " " + someWord(rng, lines)
		}
		return out, fmt.Sprintf("altering row %d", i)
	}
}

// fakeRow returns a row made of the screen's own material.
func fakeRow(rng *rand.Rand, lines []string, at int) string {
	words := func(n int) string {
		w := make([]string, 1+rng.IntN(n))
		for i := range w {
			w[i] = someWord(rng, lines)
		}
		return strings.Join(w, " ")
	}
	footer := func() string {
		var w []string
		for _, l := range lines[at+1:] {
			w = append(w, strings.Fields(l)...)
		}
		if len(w) == 0 {
			return words(3)
		}
		return w[rng.IntN(len(w))] + " " + w[rng.IntN(len(w))]
	}
	switch rng.IntN(8) {
	case 0:
		return words(4)
	case 1:
		return "  " + footer()
	case 2:
		return []string{">", "❯", "›", "╰─", "  →", " │ >"}[rng.IntN(6)] + " " + words(3)
	case 3:
		return []string{"[Confirm] [Cancel]", "[Yes] [No]", "Update available", "1. Yes"}[rng.IntN(4)]
	case 4:
		return "  " + words(3)
	case 5:
		return ""
	case 6:
		return []string{">", "❯", "╰─", "│", "────────"}[rng.IntN(5)]
	}
	return footer()
}

func someWord(rng *rand.Rand, lines []string) string {
	for range 20 {
		f := strings.Fields(lines[rng.IntN(len(lines))])
		if len(f) > 0 {
			return f[rng.IntN(len(f))]
		}
	}
	return "word"
}

// sameUnder reports a mutation that leaves the rows under the line
// reading as they did, as the check reads them (runs of spaces folded):
// blank rows at the end, two equal rows swapped, or a row the agent
// redraws by itself swapped for another of its recorded forms.
func sameUnder(agent string, lines, mutated []string, at int) bool {
	read := func(l []string) []string {
		rows := trimEnd(flatRows(l))
		for i, r := range rows {
			for _, re := range changingRows[agent] {
				if re.MatchString(r) {
					rows[i] = "\x00changing"
				}
			}
		}
		return rows
	}
	return slices.Equal(read(lines[at+1:]), read(mutated[at+1:]))
}

// holdsText reports rows that repeat the typed text's last line: a row
// like that is the text typed again, lower down, not a change under it.
func holdsText(rows, last []string) bool {
	if len(last) == 0 {
		return false
	}
	for _, r := range rows {
		if strings.Contains(r, last[len(last)-1]) {
			return true
		}
	}
	return false
}
