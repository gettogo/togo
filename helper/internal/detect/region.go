package detect

import (
	"regexp"
	"strings"
)

// A prompt that names no subject can still show what it asks about:
// Auggie draws the command between "Tool "bash" requires approval:" and
// its fixed "Allow?", Droid a new file's lines between its question and
// its choices. Neither is in the fingerprint, so two such prompts look
// the same to it. The region from the question, or from the rule a
// dialog draws above it, down to the first choice is kept as drawn
// instead (Drawn), every space as it is, and compared before each key.
// Goose draws the call above a question that is always the same, as many
// rows as it needs (gooseTop).

// regionAbove is how far above its question a rule may start a dialog.
const regionAbove = 8

// promptRegion is what screen draws of p from its question, or the rule
// above it, down to its first choice; the question's line when its
// choices are on it; "" when the question is not found as drawn.
func promptRegion(screen string, p Prompt) string {
	if len(p.Options) == 0 || p.Title == "" {
		return ""
	}
	if len(screen) > maxScreenBytes {
		screen = screen[len(screen)-maxScreenBytes:]
	}
	var lines []string
	for _, l := range strings.Split(ansiSeq.ReplaceAllString(screen, ""), "\n") {
		lines = append(lines, strings.TrimRight(unbox(strings.TrimRight(stripControls(l), " \t")), " "))
	}
	first, title := wordsRe(p.Options[0].Label), wordsRe(p.Title)
	if title == nil {
		return ""
	}
	// The question nearest the bottom, then its first choice below it.
	h, o := -1, -1
	for i := len(lines) - 1; i >= 0 && i >= len(lines)-windowLines*2; i-- {
		if title.MatchString(lines[i]) {
			h = i
			break
		}
	}
	for i := h + 1; h >= 0 && first != nil && i < len(lines); i++ {
		if first.MatchString(lines[i]) {
			o = i
			break
		}
	}
	switch {
	case h < 0:
		// The question is not drawn as read (a title made up from what
		// the prompt shows): nothing more is kept than the fingerprint.
		return ""
	case o < 0:
		// The choices sit on the question's line ("Continue? [y/N]").
		return lines[h]
	}
	top := h
	if GooseAsks(p.Title) {
		top = gooseTop(lines[:h])
	} else {
		for i := h - 1; i >= 0 && i >= h-regionAbove; i-- {
			if isBorder(lines[i]) {
				top = i + 1
				break
			}
		}
	}
	var out []string
	for _, l := range lines[top:o] {
		if strings.TrimSpace(l) != "" && !isBorder(l) {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// wordsRe matches the first words of text as drawn, with any spaces or
// line break between them: a long label or question wraps.
func wordsRe(text string) *regexp.Regexp {
	words := strings.Fields(text)
	if len(words) > 3 {
		words = words[:3]
	}
	if len(words) == 0 {
		return nil
	}
	for i := range words {
		words[i] = regexp.QuoteMeta(words[i])
	}
	return regexp.MustCompile(strings.Join(words, `\s+`))
}
