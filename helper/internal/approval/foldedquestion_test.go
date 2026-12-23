package approval

import (
	"strings"
	"testing"
)

// foldAt breaks the line of s that holds words after them, the rest going
// on in the next line behind lead; a boxed line stays in its box.
func foldAt(t *testing.T, s, words, lead string) string {
	t.Helper()
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		at := strings.Index(lines[i], words)
		if at < 0 {
			continue
		}
		width := len([]rune(lines[i]))
		head, rest := lines[i][:at+len(words)], strings.TrimSpace(lines[i][at+len(words):])
		if in, ok := strings.CutSuffix(rest, "│"); ok {
			box := func(l string) string { return l + strings.Repeat(" ", width-1-len([]rune(l))) + "│" }
			head, rest = box(head), box("│"+lead+strings.TrimSpace(in))
		} else {
			rest = lead + rest
		}
		lines[i] = head + "\n" + rest
		return strings.Join(lines, "\n")
	}
	t.Fatalf("the recording does not hold %q", words)
	return ""
}

// A question is matched by every word the dialog shows of it, over as many
// lines as a narrow pane folds it, and never by a part of it.
func TestAQuestionIsMatchedWholeHoweverItIsFolded(t *testing.T) {
	for _, c := range []struct {
		file, agent, at, lead, above, prompt string
	}{
		{"vibe/real-ask-single", "vibe", "│ Which database", " ", "", "Which database should we use?"},
		{"vibe/real-ask-batch-q1", "vibe", "│ Which areas", " ", "Areas", "Which areas should change?"},
		{"cline/real-ask-single", "cline", " Which language would", " ", "", "Which language would you like me to use for the hello world script?"},
		{"kimi/real-ask-single", "kimi", "  ? Which colour", "    ", "Q1", "Which colour should the banner use?"},
		{"kimi/real-ask-other-field", "kimi", "  ? Which colour", "    ", "Q1", "Which colour should the banner use?"},
		{"droid/real-ask-single-80x24", "droid", "   Which", "   ", "", "Which color?"},
		{"crush/real-ask-single-moved", "crush", "  ?  Which colour", " ", "", "Which colour should the banner use?"},
		{"omp/real-ask-multi", "omp", "│ Which areas should", " ", "Areas", "Which areas should the new feature touch?"},
		{"omp/real-ask-single", "omp", "│ What should", " ", "", "What should I work on next?"},
		{"copilot/real-ask-single", "copilot", " Which color should", " ", "README title color", "Which color should I use for the README title?"},
		{"copilot/real-ask-other-selected", "copilot", " Which log level", " ", "level", "Which log level should the app use?\nLog level for the app"},
		{"copilot/real-ask-batch-multi", "copilot", " Please fill in", " ", "Platforms", "Platforms\n\nPlease fill in the project details."},
		{"copilot/real-ask-batch-boolean", "copilot", " Please fill in", " ", "Caching", "Caching"},
		{"copilot/real-ask-batch-text", "copilot", " Please fill in", " ", "Project name", "Project name"},
	} {
		whole := recording(t, c.file)
		folded := foldAt(t, whole, c.at, c.lead)
		for name, s := range map[string]string{"as recorded": whole, "folded": folded} {
			d, ok := readDialog(s)
			if !ok || d.agent != c.agent {
				t.Errorf("%s %s: read %v as %q's", c.file, name, ok, d.agent)
				continue
			}
			a := AskAnswer{Above: c.above, Prompt: c.prompt}
			if !d.asksFor(a) {
				t.Errorf("%s %s: asks %q", c.file, name, d.asks)
			}
			words := strings.Fields(c.prompt)
			for what, prompt := range map[string]string{
				"one word less": strings.Join(words[:len(words)-1], " "),
				"one word more": c.prompt + " again",
				"other words":   strings.Join(append([]string{"Not"}, words[1:]...), " "),
			} {
				if prompt != "" && d.asksFor(AskAnswer{Above: c.above, Prompt: prompt}) {
					t.Errorf("%s %s, %s: taken for %q", c.file, name, what, prompt)
				}
			}
		}
	}
}

// Vibe's own recording at a phone's width folds its question.
func TestARecordedFoldIsMatched(t *testing.T) {
	for _, file := range []string{"vibe/real-permission-47", "vibe/real-permission-80"} {
		d, ok := readDialog(recording(t, file))
		if !ok || !d.asksFor(AskAnswer{Prompt: "Permission for the file_system.bash tool (touch *)\ntouch x.txt"}) {
			t.Errorf("%s: %v, asks %q", file, ok, d.asks)
		}
		if d.asksFor(AskAnswer{Prompt: "Permission for the file_system.bash tool (touch *)\ntouch y.txt"}) ||
			d.asksFor(AskAnswer{Prompt: "Permission for the file_system.bash tool (touch *)"}) {
			t.Errorf("%s: taken for another request", file)
		}
	}
}

// A folded question is answered like any other.
func TestAFoldedQuestionIsAnswered(t *testing.T) {
	fastAsk(t)
	s := foldAt(t, recording(t, "vibe/real-ask-single"), "│ Which database", " ")
	gone := false
	p := &panePlay{}
	p.draw = func() string {
		if gone {
			return "\n done\n"
		}
		return s
	}
	p.key = func(_ bool, k string) { gone = k == "2" }
	a := AskAnswer{Prompt: "Which database should we use?", Choices: []string{"Postgres", "SQLite", "MongoDB"}, Labels: []string{"SQLite"}, Picks: []int{2}}
	if err := answerPane(t, p, []AskAnswer{a}); err != nil || !gone {
		t.Fatalf("%v, keys %q", err, p.calls)
	}
}

// Every agent whose field for words, or whose pick-any list, was not
// recorded as an answer needs it is refused before any key.
func TestUnrecordedAnswersAreRefusedBeforeAnyKey(t *testing.T) {
	fastAsk(t)
	for _, c := range []struct {
		file, why string
		a         AskAnswer
	}{
		{"cline/real-ask-single", textNotRecorded, AskAnswer{Prompt: "Which language would you like me to use for the hello world script?", Choices: []string{"Go", "Python", "Rust"}, Text: "Zig"}},
		{"kimi/real-ask-single", textNotRecorded, AskAnswer{Prompt: "Which colour should the banner use?", Choices: []string{"Red", "Green", "Blue"}, Text: "Teal"}},
		{"droid/real-ask-single-80x24", textNotRecorded, AskAnswer{Prompt: "Which color?", Choices: []string{"Red", "Green", "Blue"}, Text: "Teal"}},
		{"vibe/real-ask-single", textNotRecorded, AskAnswer{Prompt: "Which database should we use?", Choices: []string{"Postgres", "SQLite", "MongoDB"}, Text: "CockroachDB"}},
		{"crush/real-ask-single-moved", textNotRecorded, AskAnswer{Prompt: "Which colour should the banner use?", Choices: []string{"Red", "Green", "Blue"}, Text: "Teal"}},
		{"crush/real-ask-free-text", textNotRecorded, AskAnswer{Prompt: "Any concerns?", Text: "None"}},
		{"omp/real-ask-single", textNotRecorded, AskAnswer{Prompt: "What should I work on next?", Choices: []string{"Bug fixes"}, Text: "Docs"}},
		{"vibe/real-ask-batch-q1", severalUnread, AskAnswer{Prompt: "Which areas should change?", Multi: true, Choices: []string{"Backend", "Frontend", "Docs"}, Labels: []string{"Docs"}, Picks: []int{3}}},
		{"crush/testdata/screens/real-q2-tab2", severalUnread, AskAnswer{Prompt: "Which features?", Multi: true, Choices: []string{"Auth", "Billing", "Search"}, Labels: []string{"Auth"}, Picks: []int{1}}},
		{"crush/real-ask-yes-no", yesNoUnread, AskAnswer{Prompt: "Delete the notes file?", Choices: []string{"Yes", "No"}, Labels: []string{"Yes"}, Picks: []int{1}}},
		{"crush/real-ask-yes-no", yesNoUnread, AskAnswer{Prompt: "Delete the notes file?", Choices: []string{"Yes", "No"}, Labels: []string{"No"}, Picks: []int{2}}},
	} {
		s := recording(t, c.file)
		p := &panePlay{draw: func() string { return s }, key: func(bool, string) {}}
		err := answerPane(t, p, []AskAnswer{c.a})
		stopped(t, c.file, p, err, c.why)
		if len(p.calls) != 0 {
			t.Errorf("%s: keys %q", c.file, p.calls)
		}
	}
}

// Crush's sidebar starts where many lines go on after a gap. The question
// is read up to there, its last words too; words across that column leave
// no telling, and nothing matches.
func TestCrushQuestionBesideASidebar(t *testing.T) {
	rec := recording(t, "crush/real-ask-single-moved")
	beside := func(question, under string) string {
		s := swapped(t, rec, "  ?  Which colour should the banner use?\n", question+"\n"+under)
		lines := strings.Split(s, "\n")
		for i, l := range lines {
			if n := len([]rune(l)); n < 88 {
				lines[i] = l + strings.Repeat(" ", 90-n) + "sidebar"
			}
		}
		return strings.Join(lines, "\n")
	}
	const long = " with the longest of names, and do so in production?"
	d, ok := readDialog(beside("  ?  Shall we deploy", long+"\n"))
	if !ok || !d.asksFor(AskAnswer{Prompt: "Shall we deploy" + long}) || d.asksFor(AskAnswer{Prompt: "Shall we deploy with the longest of names, and do"}) {
		t.Errorf("%v, asks %q", ok, d.asks)
	}
	d, _ = readDialog(beside("  ?  Shall we deploy", " "+strings.Repeat("word ", 20)+"\n"))
	if d.asksFor(AskAnswer{Prompt: "Shall we deploy"}) || d.asksFor(AskAnswer{Prompt: "Shall we deploy " + strings.Repeat("word ", 17)}) {
		t.Errorf("words across the sidebar: asks %q", d.asks)
	}
	answer := []AskAnswer{{Above: "Features", Prompt: "Which?", Multi: true, Choices: []string{"Auth", "Billing"}, Labels: []string{"Auth"}}}
	page := func(line string) string { return "\n  ?  Ready to go?\n\n • " + line + "\n\n    Yup!\n" }
	if !reviewShows("crush", page("Features: Auth"), answer) || reviewShows("crush", page("Features: Auth    extra"), answer) {
		t.Error("a confirm page was read in part")
	}
}
