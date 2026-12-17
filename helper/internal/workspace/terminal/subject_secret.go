package terminal

import (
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
// changed. A line that names a secret is no title when anything after the
// name may be a value being given: a sign, a copula, a word with digits,
// signs or capitals, or the name stood in an identifier or in quotes.
// Only a plain sentence stays, the name followed by ordinary lower-case
// words ("fix the password reset form"). When in doubt, none.
func secretLine(line string) bool {
	toks := strings.Fields(line)
	words := plainWords(toks)
	for i := range words {
		n := secretAt(words, i)
		if n == 0 {
			continue
		}
		last := words[i+n-1]
		for _, w := range words[i : i+n] {
			if w.ident || w.quoted {
				return true
			}
		}
		if last.sign {
			return true
		}
		for _, t := range toks[last.tok+1:] {
			if !ordinary(t) {
				return true
			}
		}
	}
	return false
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
