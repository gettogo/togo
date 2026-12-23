package terminal

import (
	"strconv"
	"strings"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Command prompts of the agents that are answered by keys in their own
// dialog. A capture alone cannot say what an agent left out of its dialog,
// so two things must agree: the agent's record or hook names the whole
// command, and the dialog draws exactly that command, on one row, in the
// layout recorded from the agent. A command of several rows, one cut
// short, or a dialog drawn in any other way is answered in the terminal.

// drawnCommand is what a dialog says it would run. folder is where, as
// drawn, or "" for a dialog that does not say.
type drawnCommand struct{ command, folder string }

// commandDialog reads one agent's command dialog from the rows of a
// capture, blank ones left out. why says what is in the way.
type commandDialog func(rows []string) (d drawnCommand, why string)

// commandDialogs are the agents whose dialog has been recorded whole.
var commandDialogs = map[string]commandDialog{
	"copilot": copilotDialog,
	"crush":   crushDialog,
	"cursor":  cursorDialog,
	"goose":   gooseDialog,
	"kimi":    kimiDialog,
	"vibe":    vibeDialog,
}

const (
	typedLines    = "The command takes more than one line in the terminal, and only a single line can be checked from here. Answer it in the terminal."
	typedLayout   = "The terminal does not show this prompt in a form that can be checked from here. Answer it in the terminal."
	typedUnnamed  = "The agent's record does not name this one command, so the terminal's prompt cannot be checked against it. Answer it in the terminal."
	typedKeyedAsk = "This agent's question cannot be answered from here. Answer it in the terminal."
	typedFolder   = "The command would run in another folder than this conversation's. Look at it and answer it in the terminal."
)

// answeredWithKeys reports an agent whose every dialog is answered with
// keys: a question of its is never left looking answerable by default.
func answeredWithKeys(agent string) bool {
	return commandDialogs[agent] != nil
}

// readDialog reads agent's command dialog from a capture.
func readDialog(agent, screen string) (drawnCommand, string) {
	read := commandDialogs[agent]
	if read == nil {
		return drawnCommand{}, typedNotYet
	}
	var rows []string
	for l := range strings.SplitSeq(screen, "\n") {
		if l = strings.TrimRight(l, " \t\r"); l != "" {
			rows = append(rows, l)
		}
	}
	d, why := read(rows)
	switch {
	case why != "":
		return drawnCommand{}, why
	case strings.Contains(d.command, "…") || strings.Contains(d.command, "..."):
		// An agent marks what it cut this way; a command can hold the same.
		return drawnCommand{}, typedCut
	case !plainText(d.command):
		return drawnCommand{}, typedLayout
	}
	return d, ""
}

// dialogOffer is TypedOffer for the agents above, without what the
// conversation knows (conv.unnamed).
func dialogOffer(a wire.Approval) (why string, lasting bool) {
	switch {
	case commandDialogs[a.Agent] == nil:
		return typedNotYet, false
	case len(a.Options) == 0:
		return typedKind, true
	case a.Snippet == "":
		return typedUnread, false
	case a.Subject != nil && a.Subject.Kind != wire.SubjectCommand:
		return typedKind, true
	}
	d, why := readDialog(a.Agent, a.Snippet)
	if why != "" {
		return why, true
	}
	if i := a.Inspection; i != nil && i.CompleteSource() && !named(i, d.command) {
		return typedUnknown, false
	}
	return "", false
}

// named reports whether i is the agent's own word that the command is
// command, all of it.
func named(i *wire.Inspection, command string) bool {
	return i != nil && i.Source == wire.SourceHook && i.Kind == wire.SubjectCommand && !i.Redacted && i.OmittedBytes == 0 && i.Text == command
}

// provenCommand is the command of an approval whose dialog can be offered.
func provenCommand(a wire.Approval) (drawnCommand, bool) {
	if commandDialogs[a.Agent] == nil {
		return drawnCommand{}, false
	}
	if why, _ := dialogOffer(a); why != "" {
		return drawnCommand{}, false
	}
	d, _ := readDialog(a.Agent, a.Snippet)
	return d, true
}

// plainText reports printable ASCII with nothing a capture could hide.
func plainText(s string) bool {
	return s != "" && s == strings.TrimSpace(s) && !strings.HasSuffix(s, `\`) &&
		!strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r > 0x7e })
}

// lastRow is the last of rows that is text once trimmed, -1 for none.
func lastRow(rows []string, text string) int {
	for i := len(rows) - 1; i >= 0; i-- {
		if strings.TrimSpace(rows[i]) == text {
			return i
		}
	}
	return -1
}

// insideOf is a box's row without its edges, false for any other row. At
// least one blank column must stay free before the right edge: text that
// reaches it may go on.
func insideOf(row, edge string) (string, bool) {
	row = strings.TrimSpace(row)
	if len(row) < 2*len(edge) || !strings.HasPrefix(row, edge) || !strings.HasSuffix(row, edge) {
		return "", false
	}
	return row[len(edge) : len(row)-len(edge)], true
}

func roomLeft(inner string) bool { return strings.HasSuffix(inner, "  ") }

func borderRow(s, left, right string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, left) && strings.HasSuffix(s, right) &&
		strings.Trim(s[len(left):len(s)-len(right)], "─") == ""
}

// wholeOptions are the numbers of the options whose words were read whole,
// nil when all were. A long one can lose its end to the dialog's edge, and
// with it how far the permission goes: Copilot CLI's "don't ask again for
// `touch` in this directory (/Users/me/" is not agreed to from here.
func wholeOptions(options []wire.Option) []string {
	var whole []string
	for _, o := range options {
		if strings.Count(o.Label, "(") == strings.Count(o.Label, ")") && strings.Count(o.Label, "`")%2 == 0 && !strings.Contains(o.Label, "…") {
			whole = append(whole, strconv.Itoa(o.N))
		}
	}
	if len(whole) == len(options) {
		return nil
	}
	return whole
}

// SameDialog reports whether p, on screen now, draws what approval a was
// opened with: the command and where it runs. The prompt's fingerprint
// takes no spaces and does not know the folder.
func SameDialog(a wire.Approval, p detect.Prompt) bool {
	if commandDialogs[a.Agent] == nil {
		return true
	}
	was, why := readDialog(a.Agent, a.Snippet)
	now, whyNow := readDialog(a.Agent, p.Snippet)
	return why == "" && whyNow == "" && was == now
}
