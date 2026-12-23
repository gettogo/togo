package terminal

import (
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// An approval whose dialog is on the agent's screen is answered by typing
// its keys there. A person in the workspace saw the request's record, not
// the screen, so an answer is typed only where the screen can be tied to
// that record: the command, what it runs on and the very choices. Which
// dialogs that holds for is decided per agent and per kind of dialog,
// each from recorded screens of the agent; the rest are answered in the
// terminal.

// Why a dialog on the screen is not answered from the workspace.
//
// A person reads these before they try, beside the request: each says what
// is in the way and where the answer goes instead.
const (
	typedNotYet   = "This agent's prompts cannot be answered from here yet. Answer it in the terminal."
	typedKind     = "Only an agent's command and file prompts can be answered from here. Answer this one in the terminal."
	typedPlan     = "The terminal does not show the plan's text exactly, so it cannot be checked from here. Answer it in the terminal."
	typedEdit     = "The whole change is not known here. Look at it and answer it in the terminal."
	typedUnknown  = "The whole command is not known for certain here. Look at it and answer it in the terminal."
	typedNotTaken = "The terminal does not take an answer from here yet. Answer it in the terminal."
	typedPart     = "The terminal's dialog could stand for another command as well. Look at it and answer it in the terminal."
	typedUnread   = "The prompt has not been read from the terminal since the helper started. It can be answered here once it is, or in the terminal now."
	typedScrolled = "The dialog does not fit in the terminal's window. Answer it in the terminal."
	typedCut      = "The terminal's dialog shows the command cut short. Answer it in the terminal."
	typedOMPPlace = "The dialog does not say which folder or environment the command runs in. Answer it in the terminal."
	typedOMPAsk   = "The question is not in the agent's record yet. Answer it in the terminal."
	typedOMPOne   = "Only one choice from one list can be sent from here, and only when the terminal shows each choice apart. Answer it in the terminal."
	typedOMPAlike = "In the terminal this choice reads like another, or cannot be read for certain. Answer it in the terminal."
	typedOMPApart = "The agent's dialog does not show every choice of this question apart from the others, so an answer here could not be checked. Answer it in the terminal."
	typedOMPTool  = "The dialog shows only part of what this tool would do. Answer it in the terminal."
)

// TypedOffer says why an answer is not typed into the dialog approval a
// stands for, or "" when it is. lasting is set when nothing about the
// request will change that, so only the terminal can answer it.
func TypedOffer(a wire.Approval) (why string, lasting bool) {
	switch {
	case a.Answerable != nil && !*a.Answerable:
		return typedNotTaken, false
	case a.Change != "" && !inspectionMatches(a):
		return typedEdit, false
	case a.Command != "" && !inspectionMatches(a):
		return typedUnknown, false
	case a.Agent == "omp":
		return ompOffer(a)
	case a.Agent != "claude":
		return dialogOffer(a)
	case len(a.Options) == 0:
		return typedKind, true
	case a.Snippet == "":
		return typedUnread, false
	case a.Change != "":
		if _, drawn, ok := detect.ClaudeChange(a.Snippet); !ok || drawn != a.Change {
			return typedEdit, false
		}
		return "", false
	case a.Title == "Would you like to proceed?" || a.Title == "Exit plan mode?":
		return typedPlan, true
	case strings.HasPrefix(a.Title, "Do you want to make this edit to "), strings.HasPrefix(a.Title, "Do you want to create "),
		strings.HasPrefix(a.Title, "Do you want to overwrite "):
		// No hook named the change, it is not drawn whole, or it is one
		// that is not tied: every occurrence replaced, a file overwritten.
		return typedEdit, false
	case a.Subject == nil || a.Subject.Kind != wire.SubjectCommand:
		return typedKind, true
	case a.Command == "":
		// No hook named it, or the dialog could stand for two commands
		// it named: shown, as far as known, and answered in the terminal.
		return typedUnknown, false
	}
	switch detect.ClaudeCommand(a.Snippet, a.Command) {
	case detect.ShownWhole:
		return "", false
	case detect.ShownUnread:
		return typedScrolled, false
	}
	return typedPart, true
}

// ompOffer is TypedOffer for OMP, whose dialogs all leave out part of what
// they allow. A shell command drawn whole can still run in another folder
// or with variables the call set: 19.8.4 draws the same dialog with and
// without them (testdata/omp/v19/bash-cwd.txt). A question is answered as
// its record's item (ShowsQuestion), not as the approval found on screen.
func ompOffer(a wire.Approval) (why string, lasting bool) {
	switch {
	case len(a.Options) == 0:
		return typedKind, true
	case a.Snippet == "":
		return typedUnread, false
	case !strings.HasPrefix(a.Title, "Allow tool: "):
		return typedOMPAsk, false
	case a.Title != "Allow tool: bash":
		return typedOMPTool, true
	}
	switch command, shown := detect.OMPCommand(a.Snippet); {
	case shown == detect.ShownWhole && command == a.Command:
		return typedOMPPlace, true
	case shown == detect.ShownNot:
		return typedCut, true
	}
	return typedScrolled, false
}

// Inspection is for display. It must agree with the independent proof
// before a key can be sent, and can never supply missing proof.
func inspectionMatches(a wire.Approval) bool {
	i := a.Inspection
	if i == nil {
		return true
	}
	if i.Redacted || i.OmittedBytes != 0 || i.Text == "" || len(i.Text) > wire.MaxInspectionBytes ||
		!i.CompleteSource() {
		return false
	}
	if a.Change != "" {
		return i.Kind == wire.SubjectFile && i.Text == a.Path
	}
	return i.Kind == wire.SubjectCommand && i.Text == a.Command
}

// SameApproval reports whether approval a, as it is now, asks what the
// request o records: the question, what it is about, the choices and its
// expiry, which a renewal moves. The folder a command runs in is the
// conversation's, which does not change.
func SameApproval(o store.OpenRequest, a wire.Approval) bool {
	u := Asked(a, "")
	if u.Question == "" {
		u.Question = "Approval"
	}
	if u.Action.Kind == "command" || u.Action.Kind == "approval" {
		u.Action.Target = o.Action.Target
	}
	_, proven := provenCommand(a)
	return (proven || inspectionMatches(a)) && o.Question == u.Question && o.ExpiresAt == u.ExpiresAt &&
		reflect.DeepEqual(o.Choices, u.Choices) && o.Action == u.Action
}

// ShowsAsked reports whether a capture of the pane shows what the request
// o records, beyond the prompt's fingerprint: all of the command and
// nothing another command could draw, and the same choices in the same
// order.
func ShowsAsked(agent string, o store.OpenRequest, p detect.Prompt, screen string) bool {
	switch {
	case o.Action.Redacted || o.Action.OmittedBytes != 0:
		return false
	case agent == "omp" && o.Action.Kind == "command":
		if command, shown := detect.OMPCommand(screen); shown != detect.ShownWhole || command != o.Action.Command {
			return false
		}
	case commandDialogs[agent] != nil:
		if d, why := readDialog(agent, p.Snippet); why != "" || o.Action.Kind != "command" || d.command != o.Action.Command {
			return false
		}
	case agent != "claude":
		return false
	case o.Action.Kind == "command":
		if detect.ClaudeCommand(screen, o.Action.Command) != detect.ShownWhole {
			return false
		}
	case o.Action.Kind == "file":
		// The change drawn now is the one the person was shown, in the
		// question, for the same file.
		path, drawn, ok := detect.ClaudeChange(screen)
		if !ok || o.Question != p.Title+"\n\n"+drawn || (o.Action.Target != path && !strings.HasSuffix(o.Action.Target, "/"+path)) {
			return false
		}
	default:
		return false
	}
	var offered []workspace.Choice
	for _, c := range o.Choices {
		if c.ID != textChoice {
			offered = append(offered, c)
		}
	}
	return slices.EqualFunc(offered, p.Options, func(c workspace.Choice, op wire.Option) bool {
		return c.ID == strconv.Itoa(op.N) && sameWords(c.Label, op.Label)
	})
}

// ShowsQuestion reports whether a capture of the pane shows the agent's
// dialog for question q of its record and nothing besides, and where a key
// would submit it, that option is the one picked.
func ShowsQuestion(agent string, q harness.Question, option, screen string) bool {
	if keyedAsks[agent] {
		return !q.Multi && showsAsk(agent, q, option, screen)
	}
	return agent == "omp" && !q.Multi && ompAsk(q, option).AsksOnly(screen)
}

// ProvableChoice says why option of q could never be told on the agent's
// screen, or "" when it can.
func ProvableChoice(agent string, q harness.Question, option string) string {
	if keyedAsks[agent] {
		for _, o := range q.Options {
			if !drawnWhole(o.Label) {
				return typedOMPAlike
			}
		}
		if !drawnWhole(q.Prompt) {
			return typedOMPAlike
		}
		return ""
	}
	if agent != "omp" || !ompAsk(q, option).Provable() {
		return typedOMPAlike
	}
	return ""
}

func ompAsk(q harness.Question, option string) detect.OMPAsk {
	// The adapter says of every field of a form whether it is required,
	// and of a list's question never.
	a := detect.OMPAsk{Prompt: q.Prompt, Pick: -1, Limit: harness.MaxTitle, Form: q.Required != nil}
	for i, o := range q.Options {
		a.Labels, a.Details = append(a.Labels, o.Label), append(a.Details, o.Detail)
		if o.ID == option {
			a.Pick = i
		}
	}
	return a
}

// sameWords compares two texts word by word: a redraw at another width
// moves line breaks, never words.
func sameWords(a, b string) bool {
	return slices.Equal(strings.Fields(a), strings.Fields(b))
}
