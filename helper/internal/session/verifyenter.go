package session

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

// foldBadge is the agents' own sign for a paste the input folded instead
// of showing it: Pi draws "[paste #N +L lines]" or "[paste #N C chars]",
// Claude Code "[Pasted text #N +L lines]" and OpenCode "[Pasted ~L lines]".
// The badge ends the input's row, after the prompt mark when the agent
// draws one. It is the agent's own word that the text is in the line, so
// it counts as the screen showing what was typed.
var foldBadge = regexp.MustCompile(`(?:^| )\[(?:(?:paste|Pasted text) #[1-9][0-9]*[^\]]*|Pasted ~[0-9]+ lines)\]$`)

// foldMin is fewer characters than any agent folds a one-line paste at
// (OpenCode, the lowest, folds above 150).
const foldMin = 100

// verifyCSI strips the ANSI cursor and colour sequences a raw capture can
// carry, so a screen is compared as the text the user sees.
var verifyCSI = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]")

// VerifyTypedOnScreen reports whether a captured screen shows text that was
// typed into the pane: the typed line ends a row and is matched in full,
// not as a piece of a longer or shorter line, or the pane shows one of the
// agents' signs for a paste it folded. Of text with several lines the last
// one is matched, where the cursor is left. A screen that shows a dialog,
// another program, or a draft swapped in between does not show it, so the
// caller presses nothing.
//
// A row that ends with the typed line counts wherever it is, so a caller
// that reads a whole pane compares against what the pane showed before it
// typed (typeReply does); one that reads the agent's input line alone
// needs no more than this.
//
// The error never quotes the typed text: a capture can carry anything the
// pane drew, and the typed text must not leak into a log or an error.
func VerifyTypedOnScreen(screen, typed string) error {
	if typedLine(typed) == "" {
		return errors.New("no typed line to verify on the screen")
	}
	if typedShown(screen, typed) == 0 {
		return errors.New("the screen does not show the typed line, so Enter was not pressed")
	}
	return nil
}

// typedShown counts the rows of a captured screen on which the typed line
// ends, and the fold badges when the text is one an agent could fold.
func typedShown(screen, typed string) int {
	want := typedLine(typed)
	if want == "" {
		return 0
	}
	folds := strings.Contains(typed, "\n") || utf8.RuneCountInString(typed) > foldMin
	rows := verifyRows(screen)
	n := 0
	for i, row := range rows {
		if endsTyped(rows, i, want) || folds && foldBadge.MatchString(row) {
			n++
		}
	}
	return n
}

// endsTyped reports whether the typed line ends on rows[i]: whole on that
// row, after whatever prompt mark starts it, or wrapped by the agent's
// input over the rows above, each of which is then a piece of the line
// from its first character to its last. A wrap at a space drops the space.
func endsTyped(rows []string, i int, want string) bool {
	for ; i >= 0 && rows[i] != ""; i-- {
		if strings.HasSuffix(rows[i], want) {
			return true
		}
		if !strings.HasSuffix(want, rows[i]) {
			return false
		}
		want = strings.TrimRight(want[:len(want)-len(rows[i])], " ")
	}
	return false
}

// typedLine is the last line of typed that holds text, in the form a
// captured row shows it: the line the cursor ends on, or the one above
// the empty lines a paste ends with.
func typedLine(typed string) string {
	for {
		i := strings.LastIndexByte(typed, '\n')
		if line := verifyRow(typed[i+1:]); line != "" || i < 0 {
			return line
		}
		typed = typed[:i]
	}
}

// verifyRows splits a capture into rows and reads each as the user sees it:
// escape sequences gone, box-drawing marks and runs of spaces folded.
func verifyRows(screen string) []string {
	rows := strings.Split(verifyCSI.ReplaceAllString(screen, ""), "\n")
	for i, row := range rows {
		rows[i] = verifyRow(row)
	}
	return rows
}

func verifyRow(line string) string {
	return strings.Join(strings.Fields(strings.Trim(line, "│┃| ")), " ")
}
