package engine

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/session"
)

// Adapters that declare no input line (Pi, Copilot, Goose, Kimi,
// Droid, Auggie, Vibe, Aider, …) type slash commands into TUIs with the
// same completion popups as omp, whose popup once took the Enter and left
// the command unsent while the phone was told it was set. For them a typed
// command is checked by the screen row it shows on: the command is typed,
// the row it ends on is found by the rule every sender shares
// (session.TypedCheck, against the screen before typing), Enter is
// pressed, and that row must stop holding it. A row that holds another
// command instead is a completion that took the Enter: it is emptied and
// nothing is called sent.

// screenRows splits a capture into rows, escape sequences and odd spaces
// gone.
func screenRows(screen string) []string {
	rows := strings.Split(ansiCSI.ReplaceAllString(screen, ""), "\n")
	for i, r := range rows {
		rows[i] = strings.TrimRight(plainSpaces(r), " \t\r")
	}
	return rows
}

// endsWith reports a row that ends with text, as an input line shows it
// (the cursor sits after it).
func endsWith(row, text string) bool {
	return strings.HasSuffix(squash(strings.Trim(row, "│┃| ")), squash(text))
}

// rowCommand is the slash command a row shows, if any: the text from its
// last " /" (or its start).
func rowCommand(row string) string {
	r := strings.TrimSpace(strings.Trim(row, "│┃| "))
	if i := strings.LastIndex(r, " /"); i >= 0 {
		r = r[i+1:]
	}
	// A command's name follows the slash at once: "/ commands" is a key
	// hint (Copilot CLI's footer: "· / commands   Claude Haiku 5.5").
	if !strings.HasPrefix(r, "/") || len(r) < 2 || r[1] == ' ' || r[1] == '\t' {
		return ""
	}
	return r
}

// genericSubmit types text without Enter, finds its row, presses Enter
// and checks the rows from there down let go of it, with one more Enter
// if they did not. A completion popup can sit under the input line, so
// the whole stretch to the bottom is read, not one row. A command the
// screen does not show where the screen before typing did not (an earlier
// echo of it, a dialog's row, a screen that cannot be read) gets no
// Enter, the first or the second: each rests on its own read.
func (e *Engine) genericSubmit(ctx context.Context, s *sess, text string) error {
	before, err := e.cfg.Screen(ctx, s.id)
	if err != nil {
		// Enter could never follow: the command is not left unsent.
		return &harness.FallbackError{Reason: "source",
			Detail: s.ad.Name + "’s screen could not be read. Nothing was typed."}
	}
	// A command's own list may stand under its line: the check carries
	// that exception (ListedBy); a modal over the line still holds
	// Enter back, and typedAt reads that from the same screen.
	check := session.NewTypedCheck(s.ad.Adapter.Adapter, before, text).ListedBy(commandList(s))
	if err := e.cfg.Typist.Type(ctx, s.id, text, false, false); err != nil {
		return err
	}
	row, why := -1, error(nil)
	for deadline := time.Now().Add(e.scaled(submitWait)); ; {
		if row, why = e.typedAt(ctx, s, check); why == nil {
			break
		}
		if time.Now().After(deadline) || !e.pause(ctx) {
			break
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if why != nil {
		// Pressing Enter would be a guess, so nothing is pressed.
		return notEntered(s, why)
	}
	if err := e.cfg.Typist.Keys(ctx, s.id, "Enter"); err != nil {
		return err
	}
	for try := 0; ; try++ {
		other, taken, seen := e.letGo(ctx, s, text, row)
		if taken {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if other != "" {
			e.emptyRow(ctx, s, other)
			return &harness.FallbackError{Reason: "source",
				Detail: s.ad.Name + " changed the command in its input line to “" + clipText(other) + "”. Nothing was run."}
		}
		if !seen {
			// The last read failed: there is no evidence of what the line
			// holds now, so a second Enter is not pressed.
			return &harness.FallbackError{Reason: "source",
				Detail: s.ad.Name + "’s screen could not be read after Enter; Enter was not pressed again. Check the terminal."}
		}
		if try >= 1 {
			return &harness.FallbackError{Reason: "source",
				Detail: s.ad.Name + " did not take Enter: “" + clipText(text) + "” is still in its input line. Check the terminal."}
		}
		// The second Enter rests on a read of its own that still shows
		// the command, not on what a read earlier in the wait saw.
		if _, why := e.typedAt(ctx, s, check); why != nil {
			return notEntered(s, why)
		}
		if err := e.cfg.Typist.Keys(ctx, s.id, "Enter"); err != nil {
			return err
		}
	}
}

// letGo waits for the rows from row down to stop holding text. other is
// the command a completion put there instead, when the lowest row that
// shows a command shows another one. seen reports whether the last read
// of the screen succeeded: what an earlier one showed is not what the
// line holds now, so the caller can tell “still held” from “unknown”.
func (e *Engine) letGo(ctx context.Context, s *sess, text string, row int) (other string, taken, seen bool) {
	deadline := time.Now().Add(e.confirmWait(submitWait))
	for {
		screen, err := e.cfg.Screen(ctx, s.id)
		if seen = err == nil; !seen {
			other = ""
		} else {
			rows := screenRows(screen)
			holding := false
			other = ""
			for i := len(rows) - 1; i >= min(row, len(rows)); i-- {
				if endsWith(rows[i], text) {
					holding = !newPromptBelow(rows, i, text)
					break
				}
				if other == "" && strings.TrimSpace(rows[i]) != "" {
					if cmd := rowCommand(rows[i]); cmd != "" {
						other = cmd
					}
				}
			}
			if !holding && other == "" {
				return "", true, true
			}
			if !holding && time.Now().After(deadline) {
				return other, false, seen
			}
			if holding {
				other = ""
			}
		}
		if time.Now().After(deadline) || !e.pause(ctx) {
			return other, false, seen
		}
	}
}

// newPromptBelow reports whether a row under rows[i], which holds text
// after its prompt mark, starts with the same mark: the TUI drew a fresh
// input line under the command it took, which it keeps on screen as the
// echo of what was sent (Goose 1.57: "> /mode chat", its reply, then
// "> Enter to send · Ctrl+J newline").
func newPromptBelow(rows []string, i int, text string) bool {
	r := strings.TrimSpace(strings.Trim(rows[i], "│┃| "))
	k := strings.LastIndex(r, strings.TrimSpace(text))
	if k <= 0 {
		return false
	}
	mark := strings.TrimSpace(r[:k])
	if mark == "" || strings.ContainsAny(mark, " /") {
		return false
	}
	for _, below := range rows[i+1:] {
		b := strings.TrimSpace(strings.Trim(below, "│┃| "))
		if b == mark || strings.HasPrefix(b, mark+" ") {
			return true
		}
	}
	return false
}

// emptyRow backspaces a command a completion left in the input line.
func (e *Engine) emptyRow(ctx context.Context, s *sess, cmd string) {
	keys := make([]string, min(utf8.RuneCountInString(cmd)+8, maxBackspaces))
	for i := range keys {
		keys[i] = "BSpace"
	}
	_ = e.cfg.Typist.Keys(ctx, s.id, keys...)
}
