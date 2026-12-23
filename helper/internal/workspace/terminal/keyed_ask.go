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
var keyedAsks = map[string]bool{"copilot": true, "kimi": true, "vibe": true}

// refusedAsks say why the questions of an agent whose commands are
// answered are not.
var refusedAsks = map[string]string{
	"crush":  "The agent's dialog says more about the question than its record does, and that is not shown here. Answer it in the terminal.",
	"cursor": "A choice of this question takes several keys in the terminal, which cannot be checked one by one from here. Answer it in the terminal.",
}

// KeyedAsk reports whether agent's questions are answered with keys here.
func KeyedAsk(agent string) bool { return agent == "omp" || keyedAsks[agent] }

// drawnWhole reports whether text of a record can be compared with a
// dialog: it is all there, not cut by the reader of the record.
func drawnWhole(text string) bool {
	return strings.TrimSpace(text) != "" && !strings.HasSuffix(strings.TrimSpace(text), "…")
}

// showsAsk reports whether screen draws question q and nothing else to
// answer: its words, its choices in order and what is said of each. On
// Kimi's last page, which a single question has too, it must show q with
// option as the one answer given.
func showsAsk(agent string, q harness.Question, option, screen string) bool {
	c, ok := detect.ParseChoice(screen)
	if !ok || c.Multi || c.Toggle || c.Typing || c.Tabs > 1 {
		return false
	}
	if c.Review {
		return agent == "kimi" && kimiReviews(q, option, screen)
	}
	if !sameWords(c.Prompt, q.Prompt) {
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

// kimiReviews reads the page Kimi 2.5.3 ends every question on: "Q" and
// the question, "→" and its answer, then Submit under the cursor.
func kimiReviews(q harness.Question, option, screen string) bool {
	label := ""
	for _, o := range q.Options {
		if o.ID == option {
			label = o.Label
		}
	}
	var rows []string
	for l := range strings.SplitSeq(screen, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			rows = append(rows, l)
		}
	}
	at := lastRow(rows, "Review your answer before submit")
	if at < 0 || at+5 >= len(rows) || label == "" {
		return false
	}
	asked, ok := strings.CutPrefix(rows[at+1], "Q ")
	given, answered := strings.CutPrefix(rows[at+2], "→ ")
	return ok && answered && sameWords(asked, q.Prompt) && sameWords(given, label) &&
		rows[at+3] == "Ready to submit your answers?" && sameWords(rows[at+4], "→ [1] Submit") && sameWords(rows[at+5], "[2] Cancel")
}
