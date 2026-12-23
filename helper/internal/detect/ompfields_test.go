package detect

import (
	"slices"
	"strings"
	"testing"
)

// The two forms recorded on 19.0.1, as their records name them. The text
// fields are kept: no answer types words.
func colorFields() OMPFields {
	return OMPFields{
		{Prompt: "Which color should the button be?", Labels: []string{"Red", "Green", "Blue"}, Other: true, Picks: []int{1}},
		{Prompt: "Button text", Kept: true},
	}
}

func platformFields() OMPFields {
	return OMPFields{
		{Prompt: "Which platforms?", Labels: []string{"iOS", "macOS", "Linux"}, Other: true, Multi: true, Picks: []int{0, 1}},
		{Dropdown: true, Prompt: "Region", Labels: []string{"Europe", "United States"}, Picks: []int{1}},
		{Prompt: "Notes", Kept: true},
	}
}

func TestOMPFieldsAreShownWhole(t *testing.T) {
	color := OMPFields{{Prompt: "Which color should the button be?", Labels: []string{"Red", "Green", "Blue"}, Other: true, Picks: []int{1}}}
	remove := OMPFields{{Prompt: "Delete the build folder?", Labels: []string{"Yes", "No"}, Other: true, Picks: []int{1}}}
	keep := OMPFields{{Prompt: "Delete the build folder?", Labels: []string{"Yes, delete it", "No, keep it"}, Other: true, Picks: []int{1}}}
	for _, c := range []struct {
		screen          string
		fields          OMPFields
		shown, answered bool
	}{
		{"real-form-open", colorFields(), true, false},
		{"real-form-moved", colorFields(), true, false},
		{"real-form-text-empty", colorFields(), true, false},
		{"real-form-text-typed", colorFields(), true, false},
		{"real-form-submit", colorFields(), true, true},
		{"real-form-checkbox", platformFields(), true, false},
		{"real-form-checkbox-toggled", platformFields(), true, false},
		{"real-form-select", platformFields(), true, false},
		{"real-form-select-changed", platformFields(), true, false},
		{"real-form-textarea-typed", platformFields(), true, false},
		{"v19/ask-open", color, true, false},
		{"v19/ask-submit", color, true, true},
		{"v19/ask-ascii-submit", color, true, true},
		{"v19/flag-submit", remove, true, true},
		// Marked to go back to, but the same form.
		{"v19/ask-flagged", remove, true, false},

		// Fewer questions than the form has, more, another order.
		{"real-form-open", color, false, false},
		{"real-form-submit", color, false, false},
		{"v19/ask-submit", colorFields(), false, false},
		{"real-form-checkbox", OMPFields{platformFields()[1], platformFields()[0], platformFields()[2]}, false, false},
		// A paragraph the record does not hold.
		{"v19/ask-intro", keep, false, false},
		{"v19/ask-intro-submit", keep, false, false},
		{"v19/ask-gone", color, false, false},
	} {
		f, _ := ParseForm(ompScreen(t, c.screen))
		if shown, answered := c.fields.Shown(f), c.fields.Answered(f); shown != c.shown || answered != c.answered {
			t.Errorf("%s: shown %v, answered %v", c.screen, shown, answered)
		}
	}
}

// On Submit the picks are the only ones checked, each question is whole,
// and every other question of the record is there.
func TestOMPFieldsAnsweredOnlyWithTheirPicks(t *testing.T) {
	for name, change := range map[string]func(*OMPField){
		"another pick":   func(q *OMPField) { q.Picks = []int{2} },
		"no pick":        func(q *OMPField) { q.Picks = nil },
		"a pick more":    func(q *OMPField) { q.Multi, q.Picks = true, []int{1, 2} },
		"a shorter list": func(q *OMPField) { q.Labels = q.Labels[:2] },
		"half a question": func(q *OMPField) {
			q.Prompt = strings.TrimSuffix(q.Prompt, " be?")
		},
	} {
		o := colorFields()
		change(&o[0])
		if f, ok := ParseForm(ompScreen(t, "real-form-submit")); !ok || o.Answered(f) {
			t.Errorf("%s: read %v, taken for the answer", name, ok)
		}
	}
}

// Boxes are told one by one: a box whose check would not show, or that
// reads like one left out, is not.
func TestOMPBoxesAreToldApart(t *testing.T) {
	labels := []string{"Delete the build folder now", "Delete the build folder later", "No", "Ask me later"}
	for _, c := range []struct {
		picks []int
		width int
		want  bool
	}{
		{[]int{2, 3}, 96, true},
		{[]int{0, 1}, 96, true},
		{[]int{0, 2}, 96, false},
		{[]int{2, 3}, 50, false}, // the last one is past the edge
		{[]int{2, 3}, 68, false}, // its tick shows, not all of its words
		{[]int{2, 2}, 96, false},
		{nil, 96, false},
	} {
		if got := (OMPField{Labels: labels, Multi: true, Other: true, Picks: slices.Clone(c.picks)}).Told(c.width); got != c.want {
			t.Errorf("%v in %d cells: %v", c.picks, c.width, got)
		}
	}
}

// Recorded on 19.8.4: text above the first question stays, text above a
// later one or below the last shows only while that one is open.
func TestOMPFieldsHoldTheTextAboveThem(t *testing.T) {
	const size, next = "The build folder holds 3 GB.",
		"Pick every platform the release is for. The ones left out are built next week, after the signing keys are renewed."
	three := func(first, second string) OMPFields {
		return OMPFields{
			{Above: first, Prompt: "Delete the build folder?", Labels: []string{"Yes", "No"}, Other: true, Picks: []int{0}},
			{Above: second, Prompt: "Which platforms?", Labels: []string{"iOS", "macOS", "Linux"}, Other: true, Multi: true, Picks: []int{0, 2}},
			{Dropdown: true, Prompt: "Region", Labels: []string{"Europe", "Asia"}, Picks: []int{1}},
		}
	}
	remove := func(above string) OMPFields { return three(above, "")[:1] }
	two := func(above string) OMPFields {
		return OMPFields{three("", "")[0], {Above: above, Prompt: "Really?", Labels: []string{"Yes", "No"}, Other: true, Picks: []int{0}}}
	}
	const listed = "In a div.\nBare words slanted strong rm -rf link.\n1. One\n2. Two\nBig\nSmall\nLine one\nline two"
	for _, c := range []struct {
		screen          string
		fields          OMPFields
		shown, answered bool
	}{
		{"fields-open", three(size, next), true, false},
		{"fields-boxes", three(size, next), true, false},
		{"fields-select", three(size, next), true, false},
		{"fields-submit", three(size, next), true, true},
		{"text-open", remove(listed), true, false},
		{"text-submit", remove(listed), true, true},

		{"fields-open", three("", next), false, false},
		{"fields-submit", three("", next), false, false},
		{"fields-submit", three("The build folder holds 3", next), false, false},
		{"fields-submit", three(size+" It is old.", next), false, false},
		{"fields-boxes", three(size, ""), false, false},
		{"fields-boxes", three(size, strings.TrimSuffix(next, " after the signing keys are renewed.")), false, false},
		{"text-open", remove(strings.Replace(listed, "2. Two\n", "", 1)), false, false},
		// Text below the last question, or inside one, is no field's.
		{"tail-open", two("Between."), true, false},
		{"tail-last", two("Between."), false, false},
		{"inset-open", remove(""), false, false},
	} {
		f, ok := ParseForm(ompScreen(t, "v19/"+c.screen))
		if shown, answered := c.fields.Shown(f), c.fields.Answered(f); !ok || shown != c.shown || answered != c.answered {
			t.Errorf("%s with %q: read %v, shown %v, answered %v", c.screen, c.fields[0].Above, ok, shown, answered)
		}
	}
}

// changed is a recorded form with one text put for another.
func changed(t *testing.T, name, from, to string) Form {
	t.Helper()
	s := ompScreen(t, name)
	if strings.Count(s, from) != 1 {
		t.Fatalf("%q is not once on %s", from, name)
	}
	f, ok := ParseForm(strings.Replace(s, from, to, 1))
	if !ok {
		t.Fatalf("%s with %q is no form", name, to)
	}
	return f
}

// A question's choices are its own at every step, folded or open, picked
// or left alone.
func TestOMPFieldsCompareTheirChoices(t *testing.T) {
	kept := platformFields()
	kept[1].Kept, kept[1].Picks = true, nil
	region := OMPFields{{Dropdown: true, Prompt: "Region", Labels: []string{"Europe", "Asia"}, Picks: []int{1}}}
	color := colorFields()[:1]
	blank := "│" + strings.Repeat(" ", 98) + "│\n"
	more := "│   And delete it" + strings.Repeat(" ", 82) + "│\n"
	for name, c := range map[string]struct {
		fields   OMPFields
		screen   string
		from, to string
	}{
		"folded, other choices":  {kept, "real-form-textarea-typed", "Europe   ✓ United States", "Dev      ✓ Prod         "},
		"folded, one more":       {kept, "real-form-textarea-typed", "✓ United States        ", "✓ United States   Mars "},
		"folded, another order":  {platformFields(), "real-form-textarea-typed", "✓ iOS   ✓ macOS   Linux", "✓ macOS   ✓ iOS   Linux"},
		"folded, a line more":    {colorFields(), "real-form-submit", blank + "│ ❯ Submit", more + blank + "│ ❯ Submit"},
		"dropdown, place, count": {region, "v19/ask-select-open", "1/2", "2/3"},
		"dropdown, count":        {region, "v19/ask-select-open", "1/2", "1/3"},
		"dropdown, place":        {region, "v19/ask-select-open", "1/2", "2/2"},
		"dropdown, no place":     {region, "v19/ask-select-open", "1/2", "   "},
		"open, a row more": {color, "v19/ask-open", "  ○ Other: type your own" + strings.Repeat(" ", 73) + "│\n",
			"  ○ Other: production   " + strings.Repeat(" ", 73) + "│\n│   ○ Later" + strings.Repeat(" ", 88) + "│\n"},
		"open, a label cut": {color, "v19/ask-open", "○ Green", "○ Gree…"},
		"open, no Other":    {color, "v19/ask-open", "  ○ Other: type your own", "                        "},
	} {
		whole, ok := ParseForm(ompScreen(t, c.screen))
		if !ok || !c.fields.Shown(whole) {
			t.Errorf("%s: %s is not shown as recorded", name, c.screen)
		}
		f := changed(t, c.screen, c.from, c.to)
		if c.fields.Shown(f) || c.fields.Answered(f) {
			t.Errorf("%s: taken for the same form", name)
		}
	}
}

// Recorded on 19.8.4 in 60 columns: with one box checked, the folded line
// is cut, and words typed into Other leave it as it was. In 100 columns
// they show, and a list drops them for its pick.
func TestOMPOtherWordsPastTheEdge(t *testing.T) {
	parts := OMPField{Prompt: "Which parts?", Multi: true, Other: true, Labels: []string{"Build folder one!", "Build folder two!", "Build folder 3rd!"}, Picks: []int{0}}
	really := OMPField{Prompt: "Really?", Labels: []string{"Yes", "No"}, Other: true, Kept: true}
	line := func(name string) string {
		f, ok := ParseForm(ompScreen(t, "v19/"+name))
		if !ok || f.Stop != FormSubmit {
			t.Fatalf("%s: %+v", name, f)
		}
		return formBlocks(f.Lines)[0][1]
	}
	if a, b := line("narrow-submit"), line("narrow-other-submit"); a != b {
		t.Fatalf("%q and %q", a, b)
	}
	for name, width := range map[string]int{"narrow-submit": 56, "narrow-other-submit": 56, "wide-other-submit": 96} {
		f, _ := ParseForm(ompScreen(t, "v19/"+name))
		if (OMPFields{parts, really}).Answered(f) || f.Width != width {
			t.Errorf("%s, %d cells: taken for the answer", name, f.Width)
		}
	}
	left := parts
	left.Kept, left.Picks = true, nil
	if parts.Told(56) || left.Told(56) || !parts.Told(96) || !left.Told(96) {
		t.Errorf("told %v and %v in 56 cells, %v and %v in 96", parts.Told(56), left.Told(56), parts.Told(96), left.Told(96))
	}
}

// Whether a question is a group of rows or a dropdown is the record's.
func TestOMPFieldsKeepTheirKind(t *testing.T) {
	f, _ := ParseForm(ompScreen(t, "v19/ask-select-open"))
	region := OMPField{Dropdown: true, Prompt: "Region", Labels: []string{"Europe", "Asia"}, Picks: []int{1}}
	g, _ := ParseForm(ompScreen(t, "v19/ask-open"))
	color := colorFields()[0]
	if !(OMPFields{region}).Shown(f) || !(OMPFields{color}).Shown(g) {
		t.Fatal("not shown as recorded")
	}
	region.Dropdown, color.Dropdown = false, true
	if (OMPFields{region}).Shown(f) || (OMPFields{color}).Shown(g) {
		t.Error("one kind was taken for the other")
	}
}
