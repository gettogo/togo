package standin

import (
	"fmt"
	"strconv"
	"strings"
)

// Kind is what a prompt makes the stand-in do.
type Kind int

const (
	KindEcho  Kind = iota // reply at once
	KindSlow              // reply after N seconds, working meanwhile
	KindPrint             // print N numbered lines to the terminal, then reply
	KindRun               // ask permission to run a command, then reply with the answer
	KindAsk               // ask a question with options, then reply with the answer
	KindExit              // end the agent process, cleanly
	KindStory             // one long turn: reasoning, three tools, a long reply
)

// Directive is a parsed prompt.
type Directive struct {
	Kind Kind
	N    int // seconds (SLOW, STORY) or lines (PRINT)
	// Arg is the command (RUN:) or the question (ASK).
	Arg string
	// Reply is the text of the agent's answer.
	Reply string
}

// Limits on a directive's count, so a typo cannot hang a test for hours.
const (
	maxSlowSeconds = 600
	maxPrintLines  = 5000
	// STORY takes defaultStorySeconds, or a number from min to max.
	defaultStorySeconds = 24
	minStorySeconds     = 5
	maxStorySeconds     = 120
)

// ParsePrompt reads the script a prompt carries:
//
//	ECHO <text>   or any other text: reply "Echo: <text>"
//	SLOW <n> ...  work for n seconds, then reply "Echo: <the whole prompt>"
//	PRINT <n>     print n numbered lines to the terminal, then reply
//	RUN: <cmd>    ask permission to run cmd; the reply names the answer
//	ASK <q>       ask the question q (options Red and Blue); the reply
//	              names the answer
//	EXIT          the agent process exits with status 0, as if quit
//	STORY [n]     first line of a long turn that takes about n seconds (5 to 120, 24 by
//	              default): reasoning, three tool steps and a long reply
//	              (story.go)
//
// A directive is upper case and its count a whole number in range; anything
// else is plain text and is echoed. RUN: and ASK need a stand-in that can
// raise an approval or a question (OpenCode); the others echo them.
func ParsePrompt(prompt string) Directive {
	text := strings.TrimSpace(prompt)
	directiveText := text
	line, _, _ := strings.Cut(text, "\n")
	line = strings.TrimSpace(line)
	if line == "STORY" || strings.HasPrefix(line, "STORY ") {
		directiveText = line
	}
	word, rest, _ := strings.Cut(directiveText, " ")
	if d, ok := directives[word]; ok {
		if dir, ok := d(text, strings.TrimSpace(rest)); ok {
			return dir
		}
	}
	return Directive{Kind: KindEcho, Reply: "Echo: " + text}
}

// A directive parser takes the whole prompt and what follows its word and
// reports whether it applies.
type directiveFunc func(text, rest string) (Directive, bool)

// directives maps a prompt's first word to its parser.
var directives = map[string]directiveFunc{
	"ECHO": func(text, rest string) (Directive, bool) {
		if rest == "" {
			return Directive{}, false
		}
		return Directive{Kind: KindEcho, Reply: "Echo: " + rest}, true
	},
	"SLOW": func(text, rest string) (Directive, bool) {
		n, ok := count(rest, maxSlowSeconds)
		return Directive{Kind: KindSlow, N: n, Reply: "Echo: " + text}, ok
	},
	"PRINT": func(text, rest string) (Directive, bool) {
		n, ok := count(rest, maxPrintLines)
		return Directive{Kind: KindPrint, N: n, Reply: fmt.Sprintf("Printed %d lines", n)}, ok
	},
	"RUN:": func(text, rest string) (Directive, bool) {
		return Directive{Kind: KindRun, Arg: rest, Reply: "Echo: " + text}, rest != ""
	},
	"EXIT": func(text, rest string) (Directive, bool) {
		return Directive{Kind: KindExit}, rest == ""
	},
	"STORY": func(text, rest string) (Directive, bool) {
		if rest == "" {
			return Directive{Kind: KindStory, N: defaultStorySeconds}, true
		}
		n, ok := count(rest, maxStorySeconds)
		return Directive{Kind: KindStory, N: n}, ok && n >= minStorySeconds
	},
	"ASK": func(text, rest string) (Directive, bool) {
		return Directive{Kind: KindAsk, Arg: rest, Reply: "Echo: " + text}, rest != ""
	},
}

// count reads the leading whole number of s, 0 to max.
func count(s string, max int) (int, bool) {
	field, _, _ := strings.Cut(s, " ")
	n, err := strconv.Atoi(field)
	return n, err == nil && n >= 0 && n <= max
}
