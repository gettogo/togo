package detect

import (
	"regexp"
	"strings"

	"github.com/gettogo/togo/helper/internal/wire"
)

// wordButtons is a row of two word buttons that a single key answers, by
// the agents that draw one:
//   - Crush 0.100, on a folder it has not initialised: "Would you like to
//     initialize this project?" over "Yep!     Nope". Y starts its own
//     AGENTS.md turn, N declines for good (it writes .crush/init). Typing a
//     chat prompt into it pressed whichever of y or n the text held first,
//     so the prompt was lost (seen live).
var wordButtons = []struct{ yes, no string }{
	{"Yep!", "Nope"},
}

// wordButtonSplit separates the buttons of a row.
var wordButtonSplit = regexp.MustCompile(`\s{2,}`)

// wordButtonSpan is how far above its buttons the dialog's question may
// sit: its folder path and description wrap at a phone's width.
const wordButtonSpan = 12

// matchWordButtons recognises a word-button question near the bottom of
// the screen. Its title is the first question in the dialog; the answers
// are the buttons' own keys, with no Enter (Enter would press the focused
// button, whichever it is).
func matchWordButtons(lines []string) (Prompt, bool) {
	start := max(0, len(lines)-maxFooter-1)
	for i := len(lines) - 1; i >= start; i-- {
		parts := wordButtonSplit.Split(strings.TrimSpace(lines[i]), -1)
		if len(parts) != 2 {
			continue
		}
		for _, b := range wordButtons {
			if parts[0] != b.yes || parts[1] != b.no {
				continue
			}
			title := ""
			for j := i - 1; j >= max(0, i-wordButtonSpan); j-- {
				l := strings.TrimSpace(lines[j])
				if strings.HasSuffix(l, "?") && headerRe.MatchString(l) {
					title = l
				}
			}
			if title == "" {
				return Prompt{}, false
			}
			return Prompt{
				Kind:  KindConfirm,
				Title: title,
				Options: []wire.Option{
					// Yes runs a turn of the agent's own, which is no
					// permission: the phone picks it on purpose.
					{N: 1, Label: "Yes", Role: wire.RoleOther},
					{N: 2, Label: "No", Role: wire.RoleDeny},
				},
				Keys: map[int][]string{1: {"y"}, 2: {"n"}},
			}, true
		}
	}
	return Prompt{}, false
}

// crushButtons is the button row of Crush 0.100's permission dialog, a box
// drawn over the chat (so the chat's text runs on either side of it):
// "Permission Required", the tool, path and command, then
// "Allow      Allow for Session      Deny" over "←/→ choose • enter confirm".
// Its keys are letters (a allows, s allows for the session, d denies);
// Enter would press whichever button has the focus, which the capture does
// not show.
var crushButtons = regexp.MustCompile(`│\s*Allow\s{2,}Allow for Session\s{2,}Deny\s*│`)

// crushBar is the scroll bar Crush draws one column inside the box beside
// rows that do not all fit.
var crushBar = regexp.MustCompile(`[┃│]$`)

// crushField is a labelled row of the dialog ("Tool bash", "Path …").
var crushField = regexp.MustCompile(`^ (Tool|Path|Desc|File|URL|Command) `)

// crushLines is how much of the screen's end is searched: on a narrow pane
// the dialog takes all of it, blank rows and all.
const crushLines = 200

// matchCrushPermission recognises Crush's permission dialog near the bottom
// of the screen. Only the text inside the box is read.
func matchCrushPermission(screen string) (Prompt, bool) {
	raw := lastLines(screen, crushLines)
	start := max(0, len(raw)-windowLines)
	for i := len(raw) - 1; i >= start; i-- {
		loc := crushButtons.FindStringIndex(raw[i])
		if loc == nil {
			continue
		}
		// The box's edges, in columns: the chat beside it can hold
		// characters two columns wide, and a command its own "│".
		col := cells(raw[i][:loc[0]])
		right := col + cells(raw[i][loc[0]:loc[1]]) - 1
		// inside is a row's text between the box's edges, untrimmed.
		inside := func(l string) (string, bool) {
			from, to := cellAt(l, col), cellAt(l, right)
			if from < 0 || to < 0 || !strings.HasPrefix(l[from:], "│") || !strings.HasPrefix(l[to:], "│") {
				return "", false
			}
			return l[from+len("│") : to], true
		}
		top := -1
		for j := i - 1; j >= 0 && top < 0; j-- {
			if strings.Contains(raw[j], "Permission Required") {
				top = j
			}
		}
		if top < 0 {
			return Prompt{}, false
		}
		// Labelled fields ("Tool bash", "Path …" and its wrapped
		// lines, "Desc …"), then after a blank row the command itself.
		var tool string
		var rows []string
		fields, blank, known := false, false, true
		for j := top + 1; j < i; j++ {
			t, ok := inside(raw[j])
			if bar := strings.TrimRight(t, " "); crushBar.MatchString(bar) && cells(bar) == cells(t)-1 {
				known = false // the rows scroll: some are not on screen
				t = strings.TrimRight(crushBar.ReplaceAllString(bar, ""), " ")
			}
			switch {
			case !ok:
				known = false // a row of the dialog that cannot be read
			case strings.TrimSpace(t) == "" && len(rows) == 0:
				blank = fields
			case len(rows) == 0 && crushField.MatchString(t):
				fields, blank = true, false
				if strings.HasPrefix(t, " Tool ") {
					tool = strings.TrimSpace(strings.TrimPrefix(t, " Tool "))
				}
			case blank || len(rows) > 0:
				rows = append(rows, strings.TrimRight(strings.TrimPrefix(t, "   "), " "))
			}
		}
		title := "Permission Required"
		if tool != "" {
			title = "Allow " + tool + "?"
		}
		p := Prompt{
			Kind:  KindPermission,
			Title: title,
			Options: []wire.Option{
				{N: 1, Label: "Allow", Role: wire.RoleApprove},
				{N: 2, Label: "Allow for Session", Role: wire.RoleApproveAlways},
				{N: 3, Label: "Deny", Role: wire.RoleDeny},
			},
			Keys: map[int][]string{1: {"a"}, 2: {"s"}, 3: {"d"}},
		}
		kind := SubjectKindForTool(tool)
		if kind != wire.SubjectCommand && len(trimRows(rows)) > 1 {
			known = false // a change scrolls sideways too
		}
		p.Subject, p.region = shownSubject(kind, title, rows, known), strings.Join(rows, "\n")
		return p, true
	}
	return Prompt{}, false
}
