package terminal

import (
	"regexp"
	"strings"
	"unicode"
)

// secretWord is a word that names a secret, as a label, a flag or in a
// sentence, from the start of a line or after anything but a letter, a
// digit or "_" (max_tokens is a setting). Group 2 is a flag's dashes, 3 the
// word, 4 punctuation right after it (the ":" of "password:").
var secretWord = regexp.MustCompile(`(?i)(^|[^a-z0-9_])(-{0,2})(pass(?:word|wd|phrase)?s?|pwd|secrets?|tokens?|api[ _-]?keys?|apikeys?|private[ _-]?keys?|access[ _-]?keys?|credentials?)([^a-z0-9_\s]*)`)

// labelledSecret is the name of a password in other languages given a value
// with a sign or a verb ("Passwort: …", "la contraseña es …"). Only this
// form: without a sign such a word is as likely the subject of a sentence.
var labelledSecret = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])(?:passwort|kennwort|contraseña|mot de passe|senha|clave)(?:\s*[:=]|\s+(?:is|ist|es|est|é)(?:\s|$))`)

// secretLine reports a line that may hold a secret the redaction rules do
// not know: a secret's name given a value ("password: …", "password =
// …", "--token …", "the password is …") or followed by a word with
// digits or signs in it ("password hunter2"). Such a line gives no
// subject. A secret's name in a sentence ("fix the password reset form",
// "token refresh") is no value; nor, for that reason, is "password
// swordfish", which no sign tells from "password reset".
func secretLine(line string) bool {
	if labelledSecret.MatchString(line) {
		return true
	}
	for _, m := range secretWord.FindAllStringSubmatchIndex(line, -1) {
		if end := m[7]; end < len(line) && isWordRune(rune(line[end])) {
			continue // a longer word: tokenizer, passwords_test
		}
		flag, punct := m[5] > m[4], line[m[8]:m[9]]
		rest := strings.TrimLeft(line[m[1]:], " \t")
		next, _, _ := strings.Cut(rest, " ")
		next = strings.TrimRight(next, ",.;!?)")
		switch {
		case strings.ContainsAny(punct, ":="), strings.HasPrefix(rest, ":"), strings.HasPrefix(rest, "="):
			return true
		case next == "":
		case flag, strings.EqualFold(next, "is"), strings.EqualFold(next, "was"):
			return true
		case strings.IndexFunc(next, func(r rune) bool { return !unicode.IsLetter(r) }) >= 0:
			return true
		}
	}
	return false
}

func isWordRune(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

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
