package redact

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Running every pattern over every text costs about a second per
// megabyte, and most text holds nothing any pattern could match. Each
// pattern is therefore skipped when the text it is about to read lacks a
// piece of plain text the pattern cannot match without. The test is made
// on the text the pattern itself reads, after the patterns before it
// changed it, and only ever skips: when in doubt, the pattern runs.

// needs is what a pattern cannot match without: all of every, and at
// least one of any (empty: none needed). Case-insensitive patterns name
// their words in lower case and are tested on the folded text.
type needs struct {
	every, any []string
	fold       bool
}

// asciiFolds maps the letters outside ASCII that a case-insensitive
// pattern takes for an ASCII letter (the Kelvin sign for k, the long s
// for s) to that letter, as Go's regexp folds them.
var asciiFolds = func() map[rune]byte {
	m := map[rune]byte{}
	for r := rune('a'); r <= 'z'; r++ {
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f >= utf8.RuneSelf {
				m[f] = byte(r)
			}
		}
	}
	return m
}()

// foldText lowers ASCII letters and turns each letter that folds to one
// into it; any other rune outside ASCII becomes a byte no word contains.
// Positions shift, which does not matter for a test of containment.
func foldText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			b.WriteByte(c)
			i++
			continue
		}
		r, n := utf8.DecodeRuneInString(s[i:])
		if a, ok := asciiFolds[r]; ok {
			b.WriteByte(a)
		} else {
			b.WriteByte(0x80)
		}
		i += n
	}
	return b.String()
}

// text is a string on its way through the patterns, with its folded form
// made when first needed and again after a pattern changed the string.
type text struct {
	s, folded string
	fresh     bool
}

// may reports whether a pattern with these needs could match the text.
func (t *text) may(n needs) bool {
	in := t.s
	if n.fold {
		if !t.fresh {
			t.folded, t.fresh = foldText(t.s), true
		}
		in = t.folded
	}
	for _, w := range n.every {
		if !strings.Contains(t.s, w) {
			return false
		}
	}
	if len(n.any) == 0 {
		return true
	}
	for _, w := range n.any {
		if strings.Contains(in, w) {
			return true
		}
	}
	return false
}

// set takes a pattern's output.
func (t *text) set(s string) {
	if s != t.s {
		t.s, t.fresh = s, false
	}
}

// The words below come from the patterns in redact.go and change with
// them. Separators in every are tested on the text itself: none of them
// has another case.
var (
	// tokenNeeds go with valuePatterns, in their order.
	tokenNeeds = []needs{
		{any: []string{"-----BEGIN "}},
		{any: []string{"sk-ant-"}},
		{any: []string{"sk-"}},
		{any: []string{"k_live_", "k_test_"}},
		{any: []string{"npm_"}},
		{any: []string{"glpat-"}},
		{any: []string{"hf_"}},
		{any: []string{"ASIA"}},
		{any: []string{"ghp_", "gho_", "ghu_", "ghs_", "ghr_"}},
		{any: []string{"github_pat_"}},
		{any: []string{"xox"}},
		{any: []string{"xapp-"}},
		{any: []string{"AKIA"}},
		{any: []string{"AIza"}},
		{any: []string{"eyJ"}},
		{any: []string{"ya29."}},
	}
	bearerNeeds = needs{fold: true, any: []string{"bearer", "basic"}}
	queryNeeds  = needs{fold: true, every: []string{"="}, any: []string{"code", "token", "secret", "key", "password"}}
	envNeeds    = needs{fold: true, every: []string{"="},
		any: []string{"apikey", "_key", "secret", "token", "passw", "credential", "cookie", "_auth", "auth_"}}
	flagNeeds   = needs{fold: true, every: []string{"-"}, any: []string{"api", "token", "secret", "passw"}}
	urlNeeds    = needs{every: []string{"://", "@"}}
	headerNeeds = needs{fold: true, every: []string{":"}, any: []string{"api-key", "auth-token", "authorization", "cookie"}}
	// nameWords are the words textSecretName ends in.
	nameWords   = []string{"key", "secret", "token", "passw", "credential"}
	quotedNeeds = needs{fold: true, every: []string{":"}, any: nameWords}
	spacedNeeds = needs{fold: true, every: []string{"="}, any: nameWords}
	yamlNeeds   = needs{fold: true, every: []string{":"}, any: nameWords}
)
