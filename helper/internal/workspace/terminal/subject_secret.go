package terminal

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/gettogo/togo/helper/internal/harness/redact"
)

// secretNames are the names of a secret, as plain lower-case words, in the
// languages the rule knows. A name of several words is written with
// spaces; in an identifier its parts are words of their own (API_KEY,
// apiKey).
var secretNames = []string{
	"password", "passwords", "passwd", "passphrase", "passphrases", "pwd",
	"secret", "secrets", "token", "tokens", "apikey", "apikeys", "credential", "credentials",
	"api key", "api keys", "private key", "private keys", "access key", "access keys",
	"passwort", "kennwort", "contraseña", "mot de passe", "senha", "clave",
}

// copulas give a name its value in the languages the rule knows ("the
// password is …", "la contraseña es …", "Kennwort ist …").
var copulas = map[string]bool{
	"is": true, "was": true, "are": true, "were": true, "equals": true,
	"ist": true, "war": true, "lautet": true, "es": true, "era": true,
	"est": true, "était": true, "é": true, "foi": true,
}

// plainWord is one word of a line brought to its plain form: lower case,
// with what stood around it.
type plainWord struct {
	text string
	tok  int // the whitespace-separated token it came from
	// ident: the word stood in an identifier (joined to another by _, -
	// or a change of case) or a flag; quoted: in quotes; sign: a sign
	// other than a sentence's punctuation follows it in its token.
	ident, quoted, sign bool
}

// secretLine reports a line that may hold a secret the redaction rules do
// not know. It judges the line's plain form, without markdown, quotes or
// brackets and with identifiers split into words; what is shown is not
// changed. A line that names a secret is no title when:
//   - the name stands in an identifier or in quotes, or a sign follows it;
//   - the word right after the name is no ordinary lower-case word, or is
//     "to" ("set the token to …"); a copula or a sign comes later;
//   - a value is given to the name from the front: a copula, "as", "for"
//     and the like, or a sign, between it and the name (an article or a
//     possessive may stand between too), and the word before that is no
//     ordinary lower-case word ("use hunter2 as the password");
//   - any token of the line mixes letters and digits, or has signs that no
//     path, file name or identifier of code has.
//
// A plain sentence stays ("Fix token refresh in LoginView.swift"). Only
// small words cannot be told apart: "password letmein for the login"
// stays. When in doubt, none.
func secretLine(line string) bool {
	toks := strings.Fields(line)
	words := plainWords(toks)
	named := false
	for i := range words {
		n := secretAt(words, i)
		if n == 0 {
			continue
		}
		named = true
		if givenBehind(toks, words[i:i+n]) || givenInFront(toks, words[i].tok) {
			return true
		}
	}
	if named {
		for _, t := range toks {
			if valueLike(t) {
				return true
			}
		}
	}
	return false
}

// givenBehind reports a value given to the name after it.
func givenBehind(toks []string, name []plainWord) bool {
	last := name[len(name)-1]
	for _, w := range name {
		if w.ident || w.quoted {
			return true
		}
	}
	if last.sign {
		return true
	}
	for k, t := range toks[last.tok+1:] {
		w := strings.ToLower(strings.Trim(t, edgeMarks))
		if k == 0 && (!ordinary(t) || w == "to") {
			return true
		}
		if copulas[w] || signOnly(t) {
			return true
		}
	}
	return false
}

// givenInFront reports a value given to the name from the front: the word
// before a linking word or sign, across an article or possessive.
func givenInFront(toks []string, at int) bool {
	k := at - 1
	for k >= 0 && determiners[strings.ToLower(strings.Trim(toks[k], edgeMarks))] {
		k--
	}
	if k < 1 {
		return false
	}
	link := strings.ToLower(strings.Trim(toks[k], edgeMarks))
	if !copulas[link] && !linkWords[link] && !signOnly(toks[k]) {
		return false
	}
	return !ordinary(toks[k-1])
}

// linkWords give a name its value from the front ("hunter2 as the
// password", "Swordfish als Kennwort").
var linkWords = map[string]bool{"as": true, "for": true, "como": true, "als": true, "comme": true,
	"para": true, "pour": true, "für": true}

// determiners may stand between a linking word and the name.
var determiners = map[string]bool{"the": true, "a": true, "an": true, "my": true, "your": true, "our": true,
	"his": true, "her": true, "their": true, "its": true, "this": true, "that": true,
	"el": true, "la": true, "los": true, "las": true, "un": true, "una": true, "mi": true, "tu": true, "su": true,
	"der": true, "die": true, "das": true, "ein": true, "eine": true, "mein": true, "meine": true, "dein": true,
	"le": true, "les": true, "une": true, "mon": true, "ma": true, "mes": true, "o": true, "meu": true, "minha": true}

// signOnly reports a token of signs alone ("=", ":", "->").
func signOnly(tok string) bool {
	return tok != "" && strings.IndexFunc(tok, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) < 0 &&
		strings.Trim(tok, edgeMarks) != ""
}

// codeWord is a word, a hyphenated word or contraction, an identifier of
// code or a file name: letters and digits joined by _, -, . or an
// apostrophe.
var codeWord = regexp.MustCompile(`^[\pL\pN_]+(?:[.\-'’][\pL\pN_]+)*$`)

// valueLike reports a token shaped like a value: letters and digits mixed,
// four digits or more in a row, what the redaction took out, or signs no
// path, file name or identifier of code has.
func valueLike(tok string) bool {
	w := strings.Trim(tok, edgeMarks+quoteMarks)
	if w == "" {
		return false
	}
	if strings.Contains(tok, redact.Marker) {
		return true
	}
	letter := strings.IndexFunc(w, unicode.IsLetter) >= 0
	digit := strings.IndexFunc(w, unicode.IsDigit) >= 0
	switch {
	case letter && digit, !letter && digitRun(w) >= 4:
		return true
	case strings.Contains(w, "/"), codeWord.MatchString(w):
		return false
	}
	return letter || digit
}

// secretAt is how many words of a secret's name start at words[i], 0 for none.
func secretAt(words []plainWord, i int) int {
	for _, name := range secretNames {
		parts := strings.Fields(name)
		if i+len(parts) > len(words) {
			continue
		}
		ok := true
		for k, p := range parts {
			if words[i+k].text != p {
				ok = false
				break
			}
		}
		if ok {
			return len(parts)
		}
	}
	return 0
}

// edgeMarks are what a token may have around a plain word: markdown
// marks, brackets and a sentence's punctuation.
const edgeMarks = "*~`()[]{}<>.,;!?"

// quoteMarks are quotes of any kind, an apostrophe among them.
const quoteMarks = "'\"`“”‘’«»„‚"

// plainWords splits tokens into plain words. A token that, without the
// marks around it, holds more than one word, or starts with _ or -, is an
// identifier or a flag; its words are marked so.
func plainWords(toks []string) []plainWord {
	var out []plainWord
	for ti, tok := range toks {
		quoted := strings.ContainsAny(tok, quoteMarks)
		core := strings.Trim(tok, edgeMarks+quoteMarks)
		spans := wordSpans(core)
		ident := len(spans) > 1 || strings.HasPrefix(core, "_") || strings.HasPrefix(core, "-")
		for _, sp := range spans {
			after := strings.Trim(core[sp[1]:], edgeMarks+quoteMarks)
			out = append(out, plainWord{text: strings.ToLower(core[sp[0]:sp[1]]), tok: ti,
				ident: ident, quoted: quoted, sign: after != ""})
		}
	}
	return out
}

// wordSpans are the byte spans of the words in s: runs of letters and
// digits, split where the case changes (apiKey, APIKey).
func wordSpans(s string) [][2]int {
	var spans [][2]int
	rs := []rune(s)
	start, at := -1, 0
	offs := make([]int, len(rs)+1)
	for i, r := range rs {
		offs[i] = at
		at += len(string(r))
	}
	offs[len(rs)] = at
	for i, r := range rs {
		word := unicode.IsLetter(r) || unicode.IsDigit(r)
		switch {
		case !word:
			if start >= 0 {
				spans = append(spans, [2]int{offs[start], offs[i]})
				start = -1
			}
		case start < 0:
			start = i
		case caseBreak(rs, i):
			spans = append(spans, [2]int{offs[start], offs[i]})
			start = i
		}
	}
	if start >= 0 {
		spans = append(spans, [2]int{offs[start], offs[len(rs)]})
	}
	return spans
}

// caseBreak reports a new word at rs[i]: a capital after a small letter,
// or a capital followed by a small letter after another capital.
func caseBreak(rs []rune, i int) bool {
	if !unicode.IsUpper(rs[i]) {
		return false
	}
	prev := rs[i-1]
	if unicode.IsLower(prev) {
		return true
	}
	return unicode.IsUpper(prev) && i+1 < len(rs) && unicode.IsLower(rs[i+1])
}

// ordinary reports a token that gives no value: an ordinary lower-case
// word, with a sentence's punctuation or brackets around it, that is no
// copula. What the redaction took out was a value.
func ordinary(tok string) bool {
	if strings.ContainsAny(tok, quoteMarks) || strings.Contains(tok, redact.Marker) {
		return false
	}
	w := strings.Trim(tok, edgeMarks)
	if copulas[w] {
		return false
	}
	for _, r := range w {
		if !unicode.IsLetter(r) || unicode.IsUpper(r) {
			return false
		}
	}
	return true
}

// afterWrapper is what follows a wrapper's closing tag: text on the same
// line without its leading spaces; else the next line that is not blank,
// its indent kept, so code that follows stays code.
func afterWrapper(s string) string {
	if line, _, _ := strings.Cut(s, "\n"); strings.TrimSpace(line) != "" {
		return strings.TrimLeft(s, " \t")
	}
	for {
		line, rest, ok := strings.Cut(s, "\n")
		if strings.TrimSpace(line) != "" {
			return s
		}
		if !ok {
			return ""
		}
		s = rest
	}
}

// pathParts splits a word into what goes before a path (quotes, an opening
// bracket), the path without a file:// scheme, and what goes after it
// (closing marks and punctuation).
func pathParts(w string) (lead, core, tail string) {
	core = strings.TrimLeft(w, `'"([<`)
	lead = w[:len(w)-len(core)]
	if i := strings.LastIndexFunc(core, func(r rune) bool { return !strings.ContainsRune(`'"),.;:!?]>`, r) }); i >= 0 {
		core, tail = core[:i+1], core[i+1:]
	}
	return lead, strings.TrimPrefix(core, "file://"), tail
}

// privateLines marks the lines, with words and without their marks, that
// may hold a secret: a line that alone names a secret given a value; two
// lines that are clean alone but not joined ("hunter2", then "is the
// password"); and the line right before or after a marked one, unless it
// is plainly a sentence of its own (sentence). A value often stands on
// the line next to its name ("DB_PASSWORD", then the value).
func privateLines(plains []string) []bool {
	alone := make([]bool, len(plains))
	for i, p := range plains {
		alone[i] = secretLine(p)
	}
	out := slices.Clone(alone)
	for i := 1; i < len(plains); i++ {
		if !alone[i-1] && !alone[i] && secretLine(plains[i-1]+" "+plains[i]) {
			out[i-1], out[i] = true, true
		}
	}
	marked := slices.Clone(out)
	for i, m := range marked {
		if !m {
			continue
		}
		for _, k := range []int{i - 1, i + 1} {
			if k >= 0 && k < len(plains) && !sentence(plains[k]) {
				out[k] = true
			}
		}
	}
	return out
}

// sentence reports a line that is plainly a sentence of its own: three
// words or more, none in quotes or shaped like a value (valueLike).
func sentence(line string) bool {
	toks := strings.Fields(line)
	if len(toks) < 3 {
		return false
	}
	for _, t := range toks {
		if strings.ContainsAny(t, quoteMarks) || valueLike(t) {
			return false
		}
	}
	return true
}

// hasWords reports a line with a letter or a digit in it.
func hasWords(line string) bool {
	return strings.IndexFunc(line, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) >= 0
}

// digitRun is the longest run of digits in w.
func digitRun(w string) int {
	n, best := 0, 0
	for _, r := range w {
		if unicode.IsDigit(r) {
			n++
			best = max(best, n)
		} else {
			n = 0
		}
	}
	return best
}
