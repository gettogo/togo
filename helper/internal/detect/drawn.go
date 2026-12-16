package detect

import "strings"

// Claude Code 2.1.347 asks about every edit of a file with the same
// question and choices; only the change it draws above them tells one
// edit from the next. So the fingerprint of its file dialog covers that
// drawing too: the heading, the path and the change, as far as the screen
// shows them. Without it a phone answer to one edit could be typed into
// the next edit of the same file. Other prompts keep the fingerprint they
// had, so a request kept over a helper update still finds its prompt.

// claudeFileTitles start the question of Claude Code's file dialogs.
var claudeFileTitles = []string{"Do you want to make this edit to ", "Do you want to create ", "Do you want to overwrite "}

// claudeDrawn is what Claude Code's file dialog on screen draws above its
// question, from the heading over the first rule to the last rule, or
// from the top of the screen when the rest scrolled away; "" for any
// other prompt.
func claudeDrawn(p Prompt, screen string) string {
	file := false
	for _, t := range claudeFileTitles {
		file = file || strings.HasPrefix(p.Title, t)
	}
	if !file {
		return ""
	}
	lines := window(screen)
	var rules []int
	for i, l := range lines {
		if isDashed(l) {
			rules = append(rules, i)
		}
	}
	if width, above, body, ok := claudeFenced(screen); ok && len(above) >= 2 {
		// The change read back into its lines, every space kept: a pane
		// resized redraws its rows, and an edit that changes only
		// indentation differs from another only in spaces.
		heading := CleanLine(above[len(above)-2])
		if lines, marks, ok := claudeEditLines(body, width, heading == "Create file"); ok {
			out := []string{exactDrawn, heading, CleanLine(above[len(above)-1])}
			for i, l := range lines {
				out = append(out, string(marks[i])+l)
			}
			return strings.Join(out, "\n")
		}
	}
	switch {
	case len(rules) == 0:
		return ""
	case len(rules) == 1:
		return strings.Join(lines[:rules[0]+1], "\n")
	}
	return strings.Join(lines[max(0, rules[0]-2):rules[len(rules)-1]+1], "\n")
}

// exactDrawn starts a drawing read back whole, which the fingerprint
// takes as it is; any other is taken without its spaces, as the rest of
// a prompt is.
const exactDrawn = "\x01"

// OldFingerprint is the fingerprint p had before file dialogs counted
// what they draw: a request kept over a helper update carries it.
func OldFingerprint(p Prompt) string {
	p.drawn = ""
	return fingerprint(p)
}
