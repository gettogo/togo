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
		{Prompt: "Which color should the button be?", Labels: []string{"Red", "Green", "Blue"}, Picks: []int{1}},
		{Prompt: "Button text", Kept: true},
	}
}

func platformFields() OMPFields {
	return OMPFields{
		{Prompt: "Which platforms?", Labels: []string{"iOS", "macOS", "Linux"}, Multi: true, Picks: []int{0, 1}},
		{Prompt: "Region", Labels: []string{"Europe", "United States"}, Picks: []int{1}},
		{Prompt: "Notes", Kept: true},
	}
}

func TestOMPFieldsAreShownWhole(t *testing.T) {
	color := OMPFields{{Prompt: "Which color should the button be?", Labels: []string{"Red", "Green", "Blue"}, Picks: []int{1}}}
	remove := OMPFields{{Prompt: "Delete the build folder?", Labels: []string{"Yes", "No"}, Picks: []int{1}}}
	keep := OMPFields{{Prompt: "Delete the build folder?", Labels: []string{"Yes, delete it", "No, keep it"}, Picks: []int{1}}}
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
		{[]int{2, 2}, 96, false},
		{nil, 96, false},
	} {
		if got := (OMPField{Labels: labels, Multi: true, Picks: slices.Clone(c.picks)}).Told(c.width); got != c.want {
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
			{Above: first, Prompt: "Delete the build folder?", Labels: []string{"Yes", "No"}, Picks: []int{0}},
			{Above: second, Prompt: "Which platforms?", Labels: []string{"iOS", "macOS", "Linux"}, Multi: true, Picks: []int{0, 2}},
			{Prompt: "Region", Labels: []string{"Europe", "Asia"}, Picks: []int{1}},
		}
	}
	remove := func(above string) OMPFields { return three(above, "")[:1] }
	two := func(above string) OMPFields {
		return OMPFields{three("", "")[0], {Above: above, Prompt: "Really?", Labels: []string{"Yes", "No"}, Picks: []int{0}}}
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
