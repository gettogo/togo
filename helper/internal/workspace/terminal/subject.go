package terminal

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/redact"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// subjectRunes is about where a subject is cut, at a word.
const subjectRunes = 60

var (
	// blockMark is a markdown mark that starts a line: a heading, a quote,
	// a list bullet or number, a task box.
	blockMark = regexp.MustCompile(`^(?:#{1,6}[ \t]+|>[ \t]*|[-*+][ \t]+|[0-9]{1,3}[.)][ \t]+|\[[ xX]\][ \t]+)`)
	// mdLink is a markdown link or image; its text stays.
	mdLink = regexp.MustCompile(`!?\[([^\]\n]*)\]\([^)\s]*\)`)
	// pasted is what an agent's prompt box puts for a picture or a long
	// paste.
	pasted = regexp.MustCompile(`\[(?:Image|Pasted text) #[0-9]+[^\]\n]*\]`)
	// quotedPath is a path dropped into a prompt in quotes, as a file
	// manager pastes one with spaces.
	quotedPath = regexp.MustCompile(`'(?:/|~/)[^'\n]*/[^'\n]*'|"(?:/|~/)[^"\n]*/[^"\n]*"`)
)

// subjectOf is what a prompt is about, for its conversation's title: the
// first line with words, without markdown marks, code blocks, pasted paths
// or anything shaped like a secret, cut at a word near subjectRunes. A
// prompt that starts with a slash command has none; neither has text an
// agent or the helper wraps in a tag of its own, which is not something a
// person typed.
func subjectOf(text string) string {
	text = unwrap(cleanRunes(text))
	if slashCommand(strings.TrimSpace(text)) {
		return ""
	}
	// Secrets that span lines (a PEM block) are found in the whole text, and
	// each line is read again once its markdown is gone.
	text = redact.String(text)
	fenced := false
	var plains []string
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "    ") {
			continue // code
		}
		if plain := stripMarks(trimmed); hasWords(plain) {
			plains = append(plains, plain)
		}
	}
	// A missing title is cheap, a password in a list is not.
	private := privateLines(plains)
	for i, plain := range plains {
		if private[i] {
			continue
		}
		plain = strings.TrimSpace(redact.String(" " + plain))
		if s := strings.Join(words(plain), " "); strings.IndexFunc(s, unicode.IsLetter) >= 0 {
			return cut(s, subjectRunes)
		}
	}
	return ""
}

// cleanTitle is an agent's own title as a list shows it: one line, no
// control characters or secrets, at most harness.MaxTitle runes. One that
// may hold a secret is none, and the next kind takes over. It is judged as
// a prompt is: without its marks, line by line (privateLines).
func cleanTitle(title string) string {
	var plains []string
	for _, line := range strings.Split(cleanRunes(title), "\n") {
		if plain := stripMarks(strings.TrimSpace(line)); hasWords(plain) {
			plains = append(plains, plain)
		}
	}
	if slices.Contains(privateLines(plains), true) {
		return "" // a title with a secret in it counts as none
	}
	var out []string
	for _, w := range strings.Fields(redact.String(cleanRunes(title))) {
		if !strings.Contains(w, redact.Marker) && !longRun(w) {
			out = append(out, w)
		}
	}
	return cut(strings.Join(out, " "), harness.MaxTitle)
}

// cleanRunes drops control and direction characters, keeping line breaks
// as "\n" and tabs; a joiner inside an emoji stays.
func cleanRunes(s string) string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n", string(rune(0x2028)), "\n", string(rune(0x2029)), "\n").Replace(s)
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case unicode.IsControl(r), unicode.Is(unicode.Bidi_Control, r), r == 0xfeff, r == 0x200b, r == 0x2060:
			return -1
		}
		return r
	}, s)
}

// unwrap drops the blocks an agent or the helper wraps around what it adds
// to a prompt (<system-reminder>…</system-reminder>, <environment_context>):
// a tag at the start whose name has a "-" or "_", as HTML tags do not, and
// that is closed. Whatever follows the block stays; text without one is
// returned as it is.
func unwrap(text string) string {
	all := text
	text = strings.TrimSpace(text)
	for strings.HasPrefix(text, "<") {
		end := strings.IndexByte(text, '>')
		name := ""
		if end > 1 {
			name = text[1:end]
		}
		closing := "</" + name + ">"
		i := strings.Index(text, closing)
		if !tagName(name) || i < 0 {
			break
		}
		text, all = afterWrapper(text[i+len(closing):]), ""
	}
	if all != "" {
		return all
	}
	return text
}

func tagName(name string) bool {
	if name == "" || name[0] < 'a' || name[0] > 'z' || !strings.ContainsAny(name, "-_") {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// slashCommand reports whether the prompt starts with a command such as
// /model or /review, not a path such as /Users/me/shot.png.
func slashCommand(text string) bool {
	first, _, _ := strings.Cut(text, " ")
	first, _, _ = strings.Cut(first, "\n")
	if len(first) < 2 || first[0] != '/' || strings.Contains(first[1:], "/") {
		return false
	}
	return unicode.IsLetter(rune(first[1]))
}

// stripMarks is a line without its markdown marks: block marks, links,
// emphasis, code ticks and the placeholders of pasted pictures and text.
func stripMarks(line string) string {
	for {
		m := blockMark.FindStringIndex(line)
		if m == nil {
			break
		}
		line = line[m[1]:]
	}
	line = pasted.ReplaceAllString(mdLink.ReplaceAllString(line, "$1"), " ")
	return strings.NewReplacer("**", "", "~~", "", "`", "").Replace(line)
}

// words is a line's words without secrets or long strings of letters and
// digits, with a pasted path shortened to its file name.
func words(line string) []string {
	line = quotedPath.ReplaceAllStringFunc(line, func(q string) string { return filepath.Base(strings.Trim(q, `'"`)) })
	// A path with an escaped space stays one word until it is shortened.
	line = strings.ReplaceAll(line, `\ `, "\x00")
	var out []string
	for _, w := range strings.Fields(line) {
		if strings.Contains(w, redact.Marker) || longRun(w) {
			continue
		}
		if w = shortPath(w); w != "" {
			out = append(out, strings.ReplaceAll(w, "\x00", " "))
		}
	}
	return out
}

// longRun reports a run of 20 or more letters and digits that has both: a
// key, a token or a hash a redaction pattern does not know.
func longRun(w string) bool {
	n, letter, digit := 0, false, false
	for _, r := range w + " " {
		switch {
		case r >= '0' && r <= '9':
			n, digit = n+1, true
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
			n, letter = n+1, true
		default:
			if n >= 20 && letter && digit {
				return true
			}
			n, letter, digit = 0, false, false
		}
	}
	return false
}

// shortPath gives a pasted file path or file URL as its file name, without
// quotes and with brackets and punctuation around it kept; any other word
// is returned as it is.
func shortPath(w string) string {
	lead, core, tail := pathParts(w)
	lead, tail = strings.Trim(lead, `'"`), strings.Trim(tail, `'"`)
	isPath := strings.HasPrefix(core, "/") || strings.HasPrefix(core, "~/") || strings.HasPrefix(core, "./") || strings.HasPrefix(core, "../")
	if !isPath || strings.Count(core, "/") < 2 {
		return w
	}
	base := filepath.Base(strings.TrimRight(core, "/"))
	if base == "." || base == "/" || base == ".." {
		return ""
	}
	return lead + base + tail
}

// cut shortens s to about max runes at a word, with an ellipsis. A word
// longer than that is cut inside it, never inside an emoji or between a
// letter and its accent.
func cut(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	n := max
	if i := lastSpace(r[:max+1]); i >= max/2 {
		n = i
	} else {
		for n > 0 && joined(r, n) {
			n--
		}
	}
	return strings.TrimRight(string(r[:n]), " ,.;:-–—(") + "…"
}

func lastSpace(r []rune) int {
	for i := len(r) - 1; i >= 0; i-- {
		if r[i] == ' ' {
			return i
		}
	}
	return -1
}

// joined reports whether r[n] belongs with r[n-1] in one character as a
// person sees it: a joiner, a variation selector, a skin tone, an accent,
// a tag, or the second half of a flag.
func joined(r []rune, n int) bool {
	c := r[n]
	switch {
	case r[n-1] == 0x200d, c == 0x200d, c >= 0xfe00 && c <= 0xfe0f, c >= 0x1f3fb && c <= 0x1f3ff,
		c >= 0xe0020 && c <= 0xe007f, unicode.In(c, unicode.Mn, unicode.Me):
		return true
	}
	if regional(c) {
		k := 0
		for i := n - 1; i >= 0 && regional(r[i]); i-- {
			k++
		}
		return k%2 == 1
	}
	return false
}

func regional(r rune) bool { return r >= 0x1f1e6 && r <= 0x1f1ff }

// takeSubject sets the conversation's subject from the first prompt that
// has one: typed into its main conversation, not queued or taken back.
// Later prompts leave it as it is.
func (c *conv) takeSubject(it harness.Item) {
	u := it.User
	if c.subject != "" || it.Kind != harness.KindUser || u == nil || it.Parent != "" || u.Queued || u.Withdrawn {
		return
	}
	if s := subjectOf(u.Text); s != "" {
		c.subject, c.dirty = s, true
	}
}

// titled is the conversation's title and where it comes from: a name a
// person gave, else the agent's own title, else what its first prompt is
// about, else the session's default name. The store keeps a title of a
// higher kind against a lower one (store.TitleGiven).
func (c *conv) titled() (title, from string) {
	switch {
	case c.given && c.title != "":
		return c.title, store.TitleGiven
	case c.agentTitle != "":
		return c.agentTitle, store.TitleAgent
	case c.subject != "":
		return c.subject, store.TitlePrompt
	}
	return c.title, ""
}
