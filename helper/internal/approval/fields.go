package approval

import (
	"strings"
	"unicode"
)

// Which questions an agent's dialog takes an answer to by keys, and which
// of them in words. Words go only into a field that was recorded empty with
// the cursor in it and holding words, so that both can be read back before
// Enter. This is the one list of them: the drivers ask it before the first
// key, and the engine before a question is shown, so a phone draws no field
// whose words would be refused.
//
// Not listed, for want of a recording: Cline's, Crush's, Droid's and Vibe's
// own-answer rows open and empty; Crush's free text and Kimi's fields
// holding words; the Other row of OMP's list holding words, and of its form
// open and empty; Copilot's Other row in a pick-any field or a form of
// several fields, and how such a form shows an earlier field gone back to.

// AskShape is what a question's record says of how it is answered.
type AskShape struct {
	Options []string
	Multi   bool
	// Form says the record is of OMP's form.
	Form bool
	// Filled says the field starts with words of its own (a default).
	Filled bool
}

// Why a question, or its words, are answered in the terminal.
const (
	severalUnread = "Choices picked here could not be sent for certain; answer it in the terminal"
	yesNoUnread   = "The terminal does not show which button is selected; answer it in the terminal"
	reviewAlike   = "Two of this question's choices read the same on its review page; answer it in the terminal"
	rowUnread     = "Words for this row cannot be read back for certain; type them in the terminal"
)

// AtTerminal says for each question of an agent's dialog why words for it
// are not typed from away ("" when they are), and why the dialog as a whole
// is answered in the terminal, "" when it is not. An agent that is not
// answered through its question's record has no say here.
func AtTerminal(agent string, qs []AskShape) (words []string, all string) {
	words = make([]string, len(qs))
	for i, q := range qs {
		why := ""
		words[i], why = questionAtTerminal(agent, q, i, len(qs))
		if all == "" {
			all = why
		}
	}
	return words, all
}

// questionAtTerminal is AtTerminal for question i of so many.
func questionAtTerminal(agent string, q AskShape, i, of int) (words, all string) {
	typed := len(q.Options) == 0
	switch agent {
	case "copilot":
		// Recorded: the Other row of one field alone, and a typed field.
		if !typed && (q.Multi || of > 1) {
			words = rowUnread
		}
		if q.Multi && i < of-1 {
			// A later field's Enter sends the form, which has no page that
			// lists the picks: they are seen as they go only in the last.
			all = severalUnread
		}
	case "omp":
		// No key takes a default out of its field.
		if !q.Form || !typed || q.Filled {
			words = rowUnread
		}
	case "cline", "kimi":
		words = rowUnread
	case "vibe", "droid":
		words = rowUnread
		if q.Multi || agent == "droid" && of > 1 {
			// How a pick-any question is left, and sent, was not recorded,
			// nor how Droid draws several questions.
			all = severalUnread
		}
	case "crush":
		words = rowUnread
		switch {
		case !q.Multi && len(q.Options) == 2 && q.Options[0] == "Yes" && q.Options[1] == "No":
			all = yesNoUnread
		case q.Multi && of < 2:
			// Alone it has no page that lists the picks before they go,
			// and the key that sends them is cut from its hints.
			all = severalUnread
		}
	}
	if all == "" && !q.Form && (agent == "kimi" || agent == "omp" || agent == "crush") && alikeOnReview(q) {
		all = reviewAlike
	}
	if typed && all == "" {
		all = words
	}
	return words, all
}

// unsendable says why words cannot be read back in any field: a capture
// drops the spaces at a line's end, and a line break or a tab is a key.
func unsendable(text string) error {
	switch {
	case strings.IndexFunc(text, unicode.IsControl) >= 0:
		return &AskError{"A typed answer with a line break or a tab can only be sent from the terminal"}
	case text != strings.TrimSpace(text):
		return &AskError{"A typed answer that starts or ends with a space can only be sent from the terminal"}
	}
	return nil
}

// Why words that a field was opened for stop short of Enter.
const (
	fieldShut  = "The text field did not open as expected; no words were typed. Finish in the terminal"
	fieldHeld  = "The text field already holds words, which were left as they are. Finish in the terminal"
	fieldOther = "The text field does not show exactly the words sent; Enter was not pressed. Finish in the terminal"
	fieldLong  = "An answer this long can only be typed in the terminal"
)

// alikeOnReview reports whether two answers to q could read the same on the
// page an agent lists them on before they go, where picks are joined with
// ", " (Crush adds typed words after "; "): then the page cannot prove
// which one it is about to send. Words typed at the desk that read just
// like a choice do not count: the agent is given the same words.
func alikeOnReview(q AskShape) bool {
	seen := map[string]bool{}
	for _, o := range q.Options {
		o = strings.ToLower(reviewed(o))
		if seen[o] || o == "" {
			return true
		}
		seen[o] = true
		if q.Multi && (strings.ContainsAny(o, ",;")) {
			return true
		}
	}
	return false
}

// reviewed is a label as reviews are compared: OMP's mark for the choice
// it suggests stands on the list only.
func reviewed(label string) string {
	return strings.TrimSpace(strings.ReplaceAll(normalise(label), " (Recommended)", ""))
}
