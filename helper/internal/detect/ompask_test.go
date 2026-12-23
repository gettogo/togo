package detect

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func ompScreen(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "omp", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Recorded on OMP 18.16.0 (lists), 19.0.1 (forms of several fields) and
// 19.8.4 (forms of one question): only a dialog of the one question, with
// those choices in that order, is that question's.
func TestOMPAsksOnlyOnRecordedDialogs(t *testing.T) {
	color := OMPAsk{Form: true, Prompt: "Which color should the button be?", Labels: []string{"Red", "Green", "Blue"}, Pick: 1}
	remove := OMPAsk{Form: true, Prompt: "Delete the build folder?", Labels: []string{"Yes", "No"}, Pick: 1}
	keep := OMPAsk{Form: true, Prompt: remove.Prompt, Labels: []string{"Yes, delete it", "No, keep it"}, Pick: 1}
	next := OMPAsk{Prompt: "What should I work on next?", Labels: []string{"Bug fixes", "New feature", "Refactoring"},
		Details: []string{"Find and fix known defects first; lowers risk but adds no new features.",
			"Build new functionality; adds value but may bring new bugs.", "Clean up existing code for easier maintenance; users see no change."}}
	pills := OMPAsk{Form: true, Prompt: remove.Prompt, Labels: []string{"Yes, delete everything in it", "No, keep the folder as it is", "Only the old caches"}, Pick: 1}
	long := OMPAsk{Form: true, Prompt: "Should the build folder be deleted before the next release is packaged and signed?", Labels: []string{"Yes", "No"}, Pick: 1}
	label := OMPAsk{Form: true, Prompt: "Which?", Labels: []string{"Yes, delete everything in the build folder and then start the whole release again", "No"}, Pick: 1}
	with := func(a OMPAsk, change func(*OMPAsk)) OMPAsk { change(&a); return a }
	for _, c := range []struct {
		screen string
		ask    OMPAsk
		want   bool
	}{
		{"v19/ask-open", color, true},
		{"v19/ask-moved", color, true},
		{"v19/ask-picked", color, true},
		{"v19/ask-submit", color, true},
		{"v19/ask-yes-no", remove, true},
		{"real-ask-single", next, true},
		{"real-ask-single-moved", next, true},
		{"v19/ask-pills-open", pills, true},
		{"v19/ask-pills-submit", pills, true},
		{"v19/ask-prompt-open", long, true},
		{"v19/ask-prompt-submit", long, true},
		{"v19/ask-label-open", label, true},
		{"v19/ask-label-submit", label, true},
		// The other two symbol sets, nerd and ascii.
		{"v19/ask-nerd-open", color, true},
		{"v19/ask-nerd-picked", color, true},
		{"v19/ask-nerd-submit", color, true},
		{"v19/ask-ascii-open", color, true},
		{"v19/ask-ascii-picked", color, true},
		{"v19/ask-ascii-submit", color, true},
		{"v19/ask-ascii-submit", with(color, func(a *OMPAsk) { a.Pick = 2 }), false},

		{"v19/ask-gone", color, false},
		{"v19/ask-open", with(color, func(a *OMPAsk) { a.Prompt = remove.Prompt }), false},
		{"v19/ask-open", with(color, func(a *OMPAsk) { a.Labels = []string{"Red", "Blue", "Green"} }), false},
		{"v19/ask-open", with(color, func(a *OMPAsk) { a.Labels = []string{"Red", "Green"} }), false},
		{"v19/ask-open", with(color, func(a *OMPAsk) { a.Labels = []string{"Pink", "Red", "Green", "Blue"} }), false},
		{"real-ask-single", with(next, func(a *OMPAsk) { a.Labels = a.Labels[:2] }), false},
		{"real-ask-single", with(next, func(a *OMPAsk) { a.Details = []string{"Other words.", "", ""} }), false},
		{"real-ask-single", with(next, func(a *OMPAsk) { a.Details = append([]string{"…"}, a.Details[1:]...) }), false},
		{"real-ask-single", with(next, func(a *OMPAsk) { a.Details = append([]string{"Find and fix…"}, a.Details[1:]...) }), false},
		{"real-ask-single", with(next, func(a *OMPAsk) { a.Details = append([]string{""}, a.Details[1:]...) }), false},
		{"real-ask-single", with(next, func(a *OMPAsk) {
			a.Details = append([]string{strings.Replace(a.Details[0], "adds no", "add sno", 1)}, a.Details[1:]...)
		}), false},
		{"real-ask-single", with(next, func(a *OMPAsk) { a.Details = nil }), false},
		// On Submit: another choice checked, none, or another question.
		{"v19/ask-submit", with(color, func(a *OMPAsk) { a.Pick = 2 }), false},
		{"v19/ask-submit", with(color, func(a *OMPAsk) { a.Prompt = "Which color should the button" }), false},
		{"v19/ask-submit", with(color, func(a *OMPAsk) { a.Prompt += " Red" }), false},
		{"v19/ask-prompt-submit", with(long, func(a *OMPAsk) { a.Prompt = "Should the build folder be deleted before the next" }), false},
		{"v19/ask-pills-submit", with(pills, func(a *OMPAsk) { a.Pick = 0 }), false},
		{"v19/ask-flagged", remove, false},
		// A paragraph the record does not hold, another field, a dropdown,
		// a batch, a list of boxes and a shell approval.
		{"v19/ask-intro", keep, false},
		{"v19/ask-intro-submit", keep, false},
		{"real-form-open", color, false},
		{"real-form-submit", color, false},
		{"v19/ask-select-open", OMPAsk{Form: true, Prompt: "Region", Labels: []string{"Europe", "Asia"}}, false},
		{"real-ask-tabs-second", OMPAsk{Prompt: "How should the feature ship?", Labels: []string{"Feature flag", "Direct release"}}, false},
		{"real-ask-multi", OMPAsk{Prompt: "Which areas should the new feature touch?", Labels: []string{"Backend", "Frontend", "Database"}}, false},
		{"v19/bash-cwd", OMPAsk{Prompt: "Allow tool: bash", Labels: []string{"Approve", "Approve bash for this session", "Deny"}}, false},
	} {
		if got := c.ask.AsksOnly(ompScreen(t, c.screen)); got != c.want {
			t.Errorf("%s asking %+v: %v", c.screen, c.ask, got)
		}
	}
}

// A detail cut by the record at its limit is proved by a long start of
// it, and only when it was cut there.
func TestOMPDetailsCutByTheRecord(t *testing.T) {
	whole := strings.Repeat("Build it again. ", 20)
	cut := string([]rune(whole)[:199]) + "…"
	shown := func(detail string) []ChoiceOption { return []ChoiceOption{{Label: "Red", Detail: detail}} }
	for _, c := range []struct {
		shown, record string
		limit         int
		want          bool
	}{
		{whole, cut, 200, true},
		{"Another " + whole, cut, 200, false},
		{cut[:150], cut, 200, false},
		{whole, cut, 0, false},
		{whole, cut, 100, false},
		{whole, strings.Repeat(" ", 198) + "B…", 200, false},
		{"", "", 200, true},
	} {
		if got := sameDetails(shown(c.shown), []string{c.record}, c.limit); got != c.want {
			t.Errorf("%q for %q at %d: %v", c.shown, c.record, c.limit, got)
		}
	}
}

// Two choices alike in their first 19 letters fold to the same words.
func TestOMPChoicesThatFoldAlikeAreNotTold(t *testing.T) {
	a := OMPAsk{Form: true, Prompt: "Which?", Labels: []string{"Delete the build folder now", "Delete the build folder later", "No"}}
	for pick, want := range []bool{false, false, true} {
		a.Pick = pick
		if _, told := a.folded(96); told != want {
			t.Errorf("pick %d told %v", pick, told)
		}
	}
	// A pick past the edge of a narrow box shows no check.
	past := OMPAsk{Prompt: "Which?", Labels: []string{"Yes, delete everything in it", "No, keep the folder as it is", "Only the old caches", "Ask me later"}, Pick: 3}
	if _, told := past.folded(56); told {
		t.Error("a choice past the edge was told")
	}
	// Its check shows in 80 cells, but not all of its words.
	if _, told := past.folded(80); told {
		t.Error("a choice cut by the edge was told")
	}
	if _, told := past.folded(96); !told {
		t.Error("a choice inside the edge was not told")
	}
}

// A question of two lines ends in the one the person saw: ParseChoice
// reads the last line alone.
func TestOMPAsksOnlyReadsTheWholeQuestion(t *testing.T) {
	screen := ompScreen(t, "real-ask-single")
	line := "│ What should I work on next?"
	at := strings.LastIndex(screen, line)
	longer := screen[:at] + strings.Replace(screen[at:], line, "│ Everything will be deleted. "+strings.Repeat(" ", 70)+"│\n"+line, 1)
	if (OMPAsk{Prompt: "What should I work on next?", Labels: []string{"Bug fixes", "New feature", "Refactoring"}, Details: []string{
		"Find and fix known defects first; lowers risk but adds no new features.", "Build new functionality; adds value but may bring new bugs.",
		"Clean up existing code for easier maintenance; users see no change."}}).AsksOnly(longer) {
		t.Fatal("took the last line for the question")
	}
}

// The approval says nothing of the folder the call named (/usr/local).
func TestOMPShellDialogHidesItsFolder(t *testing.T) {
	screen := ompScreen(t, "v19/bash-cwd")
	if command, shown := OMPCommand(screen); shown != ShownWhole || command != "touch b.txt" {
		t.Fatalf("read %q %v", command, shown)
	}
	if strings.Contains(screen[strings.LastIndex(screen, "╭─── x"):], "/usr/local") {
		t.Fatal("the dialog names the folder; the command could be answered")
	}
}
