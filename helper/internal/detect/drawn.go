package detect

import (
	"regexp"
	"strings"
)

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

// The fingerprint takes a prompt's words without their spaces, so a pane
// resized, which breaks the same text at other places, still shows the
// same prompt. A command is not the same without its spaces: "rm -rf
// /foo" and "rm -rf / foo" share a fingerprint. So what a prompt asks
// about is also kept as drawn, every space as it is, and compared before
// an answer is typed (approval/drawn.go).

// Drawn is what prompt p on screen asks about, exactly as drawn: the lines
// between the rules of a dialog that draws its command between dashed
// rules, otherwise the span of its line that holds the subject, spaces
// and all; for a prompt with no subject, or one of several rows, what it
// draws from its question to its first choice (region.go). A subject whose
// words are not found on one line comes back as DrawnUnread, which no
// screen matches.
func Drawn(screen string, p Prompt) string {
	if p.Subject == nil || p.region != "" && (p.Subject.Omitted != 0 || p.Subject.Whole != "" || strings.Contains(p.Subject.Text, "\n")) {
		// Read from the whole screen when the prompt was detected.
		return p.region
	}
	if _, body, ok := claudeFence(screen); ok {
		return strings.Join(body, "\n")
	}
	words := strings.Fields(p.Subject.Text)
	if len(words) == 0 {
		return DrawnUnread
	}
	for i := range words {
		words[i] = regexp.QuoteMeta(words[i])
	}
	re, err := regexp.Compile(strings.Join(words, `\s+`))
	if err != nil {
		return DrawnUnread
	}
	lines := window(screen)
	for i := len(lines) - 1; i >= 0; i-- {
		if m := re.FindString(unbox(lines[i])); m != "" {
			return m
		}
	}
	return DrawnUnread
}

// DrawnUnread stands for a subject that could not be found as drawn.
const DrawnUnread = "\x00unread"
