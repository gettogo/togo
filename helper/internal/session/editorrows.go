package session

import (
	"regexp"
	"strings"
	"unicode"
)

// The shapes that say which rows an editor's input holds, and the signs
// that say an editor clipped what it cannot show. Each comes from a
// recorded screen of a supported agent (testdata/typed,
// harness/engine/testdata/pi-editor): Claude Code's framed prompt
// between two rules, omp's box closed by "╰─", Cline's frame with its
// placeholder line, Goose's line at the screen's bottom, Amp's editor
// inside a box, and Pi's editor filling the screen.

// draftRegion is one row of the editor block the screen ahead of typing
// drew: its row on that screen and its text as the check reads it. The
// draft lines are the ones a mark may have to match (see marks).
type draftRegion struct {
	row  int
	text string
}

// inputDrafts climbs the editor block the screen ahead of typing drew,
// from the bottom: lines[] is its rows as captured, rows[] the same rows
// as the check reads them (verifyRow). The agent's bottom chrome (its
// status rows, hints) is skipped until an anchor: a draft line ("> ",
// "❯ What can I do for you?", omp's "╰─", Amp's "│ draft│") or an edge
// (the rule closing Claude Code's and Cline's frames, omp's box bottom,
// Amp's box). The block is that row and the rows above it while they
// belong: draft lines, edges, and blank rows (an editor's room). It
// stops at the first row that is none of these: chat, an echo, or the
// editor's top edge. A screen with no anchor drew no editor; its drafts
// prove nothing, which is right for a caller that compared against no
// screen at all (a line verified alone).
func inputDrafts(lines, rows []string) []draftRegion {
	tail := func(i int) bool {
		return strings.HasPrefix(lines[i], " ") && lines[i] != "" &&
			i+1 < len(lines) && (strings.HasPrefix(lines[i+1], " ") || anchorRow(lines[i+1], rows[i+1]))
	}
	i := len(lines) - 1
	for i >= 0 && !anchorRow(lines[i], rows[i]) {
		i--
	}
	if i < 0 {
		// A screen with no prompt, no box and no rule anywhere: what
		// echoes its input shows it on the screen's last row, and there
		// is nothing else it could stand on (the session's tee test
		// agent draws exactly this). Its last row is the draft.
		for i = len(lines) - 1; i >= 0; i-- {
			if lines[i] != "" {
				return []draftRegion{{row: i, text: verifyRow(lines[i])}}
			}
		}
		return nil
	}
	var out []draftRegion
	for ; i >= 0; i-- {
		if lines[i] == "" {
			out = append(out, draftRegion{row: i, text: ""}) // room the editor had
			continue
		}
		if !draftLine(lines[i]) && !edgeRow(rows[i]) && !tail(i) {
			break // chat, an echo, or the editor's top edge
		}
		out = append(out, draftRegion{row: i, text: verifyRow(lines[i])})
		if draftLine(lines[i]) {
			// Past the pane's own line the block is only its room: a
			// draft line's wrapped tails stand under it, above the
			// edge, and a chat line indented like one (Vibe draws its
			// chat indented) must not join it from above.
			for i > 0 {
				i--
				if lines[i] == "" || edgeRow(rows[i]) {
					out = append(out, draftRegion{row: i, text: verifyRow(lines[i])})
					continue
				}
				break
			}
			break
		}
	}
	return out
}

// anchorRow is a row the bottom search stops on: a draft line or an
// editor's edge. A blank row is not one — an editor whose line shows
// nothing is found through its rule or its box, and blank room under an
// agent's status line must not become an editor block.
func anchorRow(line, row string) bool {
	return draftLine(line) || edgeRow(row)
}

// draftLine reports a row the pane's input holds, read from the row as
// captured: a row opening with a box side (Amp's editor rows read
// "│ draft│", omp's clipped rows "│line 3 of a │"), or one that opens
// with a prompt mark (">", "❯", omp's "╰─") whether it is empty or
// carries a draft, a placeholder ("What can I do for you?"), a hint
// line like Goose's "Enter to send", or a fold badge. Kimi Code's box
// stands one space in (" │ > │"); Cursor Agent's line is "  → draft".
// What stands after the mark may be typed text; whether the line is the
// pane's live input or the echo of what it sent is read from where the
// row stands — the live line is the deepest draft line, and what an
// agent draws after taking a draft stands below it.
func draftLine(line string) bool {
	if boxSide.MatchString(line) || cursorPrompt.MatchString(line) {
		return true
	}
	// omp closes its box with "╰ +14 lines ─╯": a row a corner closes is
	// an edge, not a prompt, even though a prompt mark opens it.
	if edgeRow(strings.Join(strings.Fields(line), " ")) {
		return false
	}
	return promptMark.MatchString(strings.Join(strings.Fields(line), " "))
}

// boxSide opens a row drawn inside an editor's box: its side at the
// row's start (Amp, omp), or after the one space Kimi Code leaves
// before its box (" │ > draft │").
var boxSide = regexp.MustCompile(`^ ?[│┃]`)

// cursorPrompt is Cursor Agent's input line, "  → draft": two spaces,
// the arrow and the text, at the row's own start. Cursor writes arrows
// in its output too; an arrow anywhere else on a row is not its prompt.
var cursorPrompt = regexp.MustCompile(`^  → \S`)

// promptRow reports a row that opens an input line with its prompt mark,
// as the pane draws its live line or an echo of one: ">", "❯", omp's
// "╰─", Kimi Code's "> " inside its box, Cursor Agent's "  → ". A box's
// edge is not one, and neither is a row inside a box that holds no mark
// (a draft's wrapped tail).
func promptRow(line string) bool {
	if cursorPrompt.MatchString(line) {
		return true
	}
	row := verifyRow(line)
	return !edgeRow(row) && promptMark.MatchString(row)
}

// promptMark is the mark a draft line opens with, as the check reads the
// row: a bare mark (">"), or the mark with a draft, a placeholder, or a
// hint after it. A box row closed at both ends is not one, and neither
// is a row that merely begins with a sign.
var promptMark = regexp.MustCompile(`^[>❯›╰╱][─━═]*( |$)|^[╰][─━═]+\S`)

// edgeRow is an editor's horizontal edge, as the check reads the row: a
// bare rule, or a box's top or bottom edge ("╭── … model ──╮",
// "╰ +14 lines ─╯").
func edgeRow(row string) bool {
	return frameEdge.MatchString(row) || boxCorner.MatchString(row)
}

// frameEdge is a row that starts as a frame's top edge or a rule does.
// The rule may carry a note: Pi writes "─── ↑ 3 more ───" over the rows
// it hides, Amp the model's name on its frame.
var frameEdge = regexp.MustCompile(`^[╭┌┏╔]?[─━═]{3}`)

// boxCorner is a closed box's edge row: a corner character opens it and
// one closes it, whatever it carries between (Amp writes the model and
// the folder inside its edges; omp the paste count).
var boxCorner = regexp.MustCompile(`^[╭┌┏╔╰└┗╚].*[╮┐┓╗╯┘┛╝]$`)

// boxTopEdge is a box's top edge with corners: Amp (and Pi's paste box)
// draws one, and what scrolls above it is gone under its shape.
var boxTopEdge = regexp.MustCompile(`^[╭┌┏╔][─━═]*.*[╮┐┓╗]$`)

// scrollCapable are the agents whose editor clips without a mark of its
// own: Pi and Amp scroll and wrap their input, and OpenCode, Crush and
// Cline fold without drawing a badge, so a tail of the draft under a
// top edge is possible on them with no note. The others show their own
// sign instead — a fold badge (Claude Code, Pi's badge, omp's box,
// Vibe) or a scroll note — and a tail without one is another region,
// not the draft.
var scrollCapable = map[string]bool{
	"pi": true, "amp": true, "cline": true, "opencode": true, "opencode2": true, "crush": true,
}

// scrollNote names rows that say what stands above them: Pi draws
// "─── ↑ 3 more ───" over the rows its editor scrolled away.
var scrollNote = regexp.MustCompile(`[↑↓] *[0-9]+ *(more|lines|rows)`)

// verifyCSI strips the ANSI cursor and colour sequences a raw capture can
// carry, so a screen is compared as the text the user sees.
var verifyCSI = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]")

// verifyRows splits a capture into rows and reads each as the user sees it:
// escape sequences gone, box-drawing marks and runs of spaces folded.
func verifyRows(screen string) []string {
	rows := strings.Split(verifyCSI.ReplaceAllString(screen, ""), "\n")
	for i, row := range rows {
		rows[i] = verifyRow(row)
	}
	return rows
}

// verifyRow reads one row as the user sees it: an editor's box sides
// come off only when the row opens with one (Amp's and omp's rows read
// "│ … │", Kimi Code's " │ > … │"), runs of spaces fold to one, and
// trailing space goes. A pipe standing after a prompt line's text
// ("> draft |") was drawn on the line, not as a box side: it stays, so a
// line that grew a sign after the typed text does not read as the text
// alone.
func verifyRow(line string) string {
	if boxSide.MatchString(line) {
		line = strings.TrimLeft(line, "│┃ ")
		line = strings.TrimRight(line, "│┃ ")
	}
	return strings.Join(strings.Fields(line), " ")
}

// rowWords returns a row's words of three letters or more, in lower case:
// what a row says, whatever its numbers and marks are.
func rowWords(row string) []string {
	words := strings.FieldsFunc(strings.ToLower(row), func(r rune) bool { return !unicode.IsLetter(r) })
	n := 0
	for _, w := range words {
		if len([]rune(w)) >= 3 {
			words[n] = w
			n++
		}
	}
	return words[:n]
}
