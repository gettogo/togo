package terminal

import (
	"strings"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/harness"
)

// A question of one list is answered with keys in the dialogs recorded
// from these agents. The agent's record holds the question and its
// choices whole; before every key the dialog must draw exactly those, so
// a question or a choice that is wrapped, cut or another one gets none.
var keyedAsks = map[string]bool{"copilot": true}

// KeyedAsk reports whether agent's questions are answered with keys here.
func KeyedAsk(agent string) bool { return agent == "omp" || keyedAsks[agent] }

// drawnWhole reports whether text of a record can be compared with a
// dialog: it is all there, not cut by the reader of the record.
func drawnWhole(text string) bool {
	return strings.TrimSpace(text) != "" && !strings.HasSuffix(strings.TrimSpace(text), "…")
}

// showsAsk reports whether screen draws question q and nothing else to
// answer: its words, its choices in order and what is said of each.
func showsAsk(q harness.Question, screen string) bool {
	c, ok := detect.ParseChoice(screen)
	if !ok || c.Review || c.Multi || c.Toggle || c.Typing || c.Tabs > 1 || !sameWords(c.Prompt, q.Prompt) {
		return false
	}
	i := 0
	for _, row := range c.Options {
		if row.Text {
			continue // words, which are never typed from here
		}
		if i == len(q.Options) || !sameWords(row.Label, q.Options[i].Label) || row.Detail != "" && !sameWords(row.Detail, q.Options[i].Detail) {
			return false
		}
		i++
	}
	return i == len(q.Options)
}
