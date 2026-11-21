package main

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The website builds its changelog page from CHANGELOG.md and refuses a
// file it cannot place line by line, or whose words break its copy rules.
// These checks hold the file to the same shape and rules, so a line the
// site would refuse fails here, before a release.

const changelogPath = "../../../CHANGELOG.md"

var (
	changelogRelease = regexp.MustCompile(`^### (\d+\.\d+\.\d+)(?: \((\d{4}-\d{2}-\d{2})\))?$`)
	changelogGroups  = map[string]bool{"Added": true, "Changed": true, "Fixed": true}
	changelogBanned  = []string{
		"seamless", "seamlessly", "robust", "leverage", "leverages", "leveraging", "elevate", "elevates",
		"comprehensive", "delve", "effortless", "effortlessly", "unlock", "unlocks", "supercharge",
		"supercharged", "cutting-edge", "game-changer", "game-changing", "empower", "empowers",
		"ensure that", "revolutionary", "world-class", "best-in-class", "blazing", "next-gen",
	}
	changelogBareClaude = regexp.MustCompile(`\bClaude\b`)
)

// changelogShape returns what is wrong with the file's structure, as
// "line N: reason".
func changelogShape(text string) []string {
	var out []string
	bad := func(n int, format string, args ...any) {
		out = append(out, fmt.Sprintf("line %d: %s", n, fmt.Sprintf(format, args...)))
	}
	var product, release, group, intro, note bool
	var items, groups int
	var open string // the group or release still owed content
	closeGroup := func(n int) {
		if group && items == 0 {
			bad(n, "%s has no lines", open)
		}
		group = false
	}
	closeRelease := func(n int) {
		closeGroup(n)
		if release && groups == 0 && !note {
			bad(n, "the release above is empty")
		}
		release = false
	}
	lines := strings.Split(text, "\n")
	for i, raw := range lines {
		n := i + 1
		line := strings.TrimRight(raw, " \t\r")
		switch {
		case line == "" || line == "# Changelog":
		case strings.HasPrefix(line, "## "):
			closeRelease(n)
			product = true
		case strings.HasPrefix(line, "### "):
			closeRelease(n)
			m := changelogRelease.FindStringSubmatch(line)
			switch {
			case m == nil:
				bad(n, "a release heading must read \"### 1.2.3\" or \"### 1.2.3 (2026-01-31)\"")
			case !product:
				bad(n, "a release before any product heading")
			case m[2] != "":
				if _, err := time.Parse("2006-01-02", m[2]); err != nil {
					bad(n, "%s is not a date", m[2])
				}
			}
			release, note, groups = true, false, 0
		case strings.HasPrefix(line, "**") && strings.HasSuffix(line, "**") && len(line) > 4:
			closeGroup(n)
			name := line[2 : len(line)-2]
			switch {
			case !release:
				bad(n, "a group outside a release")
			case !changelogGroups[name]:
				bad(n, "unknown group %q", name)
			}
			group, items, open = true, 0, name
			groups++
		case strings.HasPrefix(line, "- "):
			if !group {
				bad(n, "a list line outside a group")
			}
			items++
		case release && !group && !note:
			note = true
		case !product && !intro:
			intro = true
		default:
			bad(n, "a line the changelog page cannot place")
		}
	}
	closeRelease(len(lines))
	if !product {
		out = append(out, "no product sections")
	}
	return out
}

// changelogWords returns the copy rules a line breaks.
func changelogWords(line string) []string {
	var out []string
	if strings.ContainsRune(line, '—') {
		out = append(out, "em dash")
	}
	if strings.ContainsRune(line, '–') {
		out = append(out, "en dash")
	}
	if strings.Count(line, "·") > 1 {
		out = append(out, "more than one middle dot")
	}
	for _, r := range line {
		if pictograph(r) {
			out = append(out, "emoji")
			break
		}
	}
	lower := strings.ToLower(line)
	for _, w := range changelogBanned {
		for at := 0; ; {
			i := strings.Index(lower[at:], w)
			if i < 0 {
				break
			}
			start, end := at+i, at+i+len(w)
			if !wordByte(lower, start-1) && !wordByte(lower, end) {
				out = append(out, fmt.Sprintf("banned word %q", w))
				break
			}
			at = end
		}
	}
	for _, loc := range changelogBareClaude.FindAllStringIndex(line, -1) {
		if !strings.HasPrefix(line[loc[1]:], " Code") {
			out = append(out, "Claude without Code")
			break
		}
	}
	return out
}

// wordByte reports whether s[i] continues a word: a letter, digit,
// underscore or hyphen.
func wordByte(s string, i int) bool {
	if i < 0 || i >= len(s) {
		return false
	}
	c := s[i]
	return c == '_' || c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// pictograph reports the ranges emoji are drawn from.
func pictograph(r rune) bool {
	return r >= 0x1F000 && r <= 0x1FAFF || r >= 0x2600 && r <= 0x27BF || r >= 0x2B00 && r <= 0x2BFF || r == 0xFE0F
}

func TestChangelogIsWhatTheSiteCanBuild(t *testing.T) {
	data, err := os.ReadFile(changelogPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, problem := range changelogShape(string(data)) {
		t.Errorf("CHANGELOG.md: %s", problem)
	}
	for i, line := range strings.Split(string(data), "\n") {
		for _, rule := range changelogWords(line) {
			t.Errorf("CHANGELOG.md: line %d: %s", i+1, rule)
		}
	}
}

func TestChangelogShapeRefusals(t *testing.T) {
	head := "# Changelog\n\nIntro.\n\n## Helper\n\n"
	for name, tc := range map[string]struct{ text, want string }{
		"good":               {head + "### 1.0.0 (2026-01-31)\n\n**Fixed**\n\n- One.\n\n### 0.9.0\n\nFirst release.\n", ""},
		"release no product": {"# Changelog\n\n### 1.0.0\n\n**Fixed**\n\n- One.\n", "a release before any product heading"},
		"heading form":       {head + "### v1.0.0\n\n**Fixed**\n\n- One.\n", "a release heading must read"},
		"bad date":           {head + "### 1.0.0 (2026-13-01)\n\n**Fixed**\n\n- One.\n", "is not a date"},
		"unknown group":      {head + "### 1.0.0\n\n**Removed**\n\n- One.\n", "unknown group"},
		"line outside group": {head + "### 1.0.0\n\n- One.\n", "a list line outside a group"},
		"empty group":        {head + "### 1.0.0\n\n**Fixed**\n\n**Added**\n\n- One.\n", "Fixed has no lines"},
		"empty release":      {head + "### 1.0.0\n\n### 0.9.0\n\nNote.\n", "the release above is empty"},
		"stray line":         {head + "### 1.0.0\n\n**Fixed**\n\n- One.\nSecond line of it.\n", "cannot place"},
		"no product":         {"# Changelog\n\nIntro.\n", "no product sections"},
	} {
		got := strings.Join(changelogShape(tc.text), "; ")
		if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

func TestChangelogWordRules(t *testing.T) {
	for line, want := range map[string]string{
		"- In Claude Code, a question showed twice.":      "",
		"- In Claude, a question showed twice.":           "Claude without Code",
		"- Claude Code and Claude's settings.":            "Claude without Code",
		"- The chat is robust now.":                       `banned word "robust"`,
		"- A file named robust-check.txt is read.":        "",
		"- Sends work — at last.":                         "em dash",
		"- Versions 1.0–2.0 are read.":                    "en dash",
		"- Fixed \U0001F389":                              "emoji",
		"- A · B · C":                                     "more than one middle dot",
		"- The helper checks 100% of `primary_key=True`.": "",
	} {
		if got := strings.Join(changelogWords(line), "; "); got != want {
			t.Errorf("%q: got %q, want %q", line, got, want)
		}
	}
}
