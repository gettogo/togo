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
const (
	typedNotYet   = "it is answered with keys in the terminal, which the workspace does not type for this agent yet"
	typedKind     = "the workspace types answers only to an agent's command and file prompts so far; answer it in the terminal"
	typedPlan     = "the plan is drawn from its markdown, so the screen does not show its text exactly; answer it in the terminal"
	typedEdit     = "the change is not known whole, from the agent's record and the screen; answer it in the terminal"
	typedUnknown  = "the whole command is not known for certain, from the agent's record and the screen; answer it in the terminal"
	typedPart     = "the screen could show another command as well; answer it in the terminal"
	typedUnread   = "the prompt has not been read from the screen since the helper started; it can be answered once it is"
	typedScrolled = "the dialog does not fit on the screen whole; answer it in the terminal"
	typedCut      = "the dialog shows the command cut short; answer it in the terminal"
	typedOMPPlace = "the dialog does not say which folder or environment the command runs in; answer it in the terminal"
	typedOMPAsk   = "the question is not in the agent's record yet; answer it in the terminal"
	typedOMPOne   = "only a question that is one choice of one list, each told apart on the screen, is answered from here; answer it in the terminal"
	typedOMPAlike = "on the screen this choice reads like another, or cannot be read for certain; answer it in the terminal"
	typedOMPTool  = "the dialog shows only part of what this tool would do; answer it in the terminal"
)

// TypedOffer says why an answer is not typed into the dialog approval a
// stands for, or "" when it is. lasting is set when nothing about the
// request will change that, so only the terminal can answer it.
func TypedOffer(a wire.Approval) (why string, lasting bool) {
	switch {
	case a.Answerable != nil && !*a.Answerable:
		return "the terminal does not take an answer from here yet", false
	case a.Change != "" && !inspectionMatches(a):
		return typedEdit, false
	case a.Command != "" && !inspectionMatches(a):
		return typedUnknown, false
	case a.Agent == "omp":
		return ompOffer(a)
	case a.Agent != "claude":
		return typedNotYet, false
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
	u := askedBy(a, "")
	if u.Question == "" {
		u.Question = "Approval"
	}
	if u.Action.Kind == "command" || u.Action.Kind == "approval" {
		u.Action.Target = o.Action.Target
	}
	return inspectionMatches(a) && o.Question == u.Question && o.ExpiresAt == u.ExpiresAt &&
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
	return agent == "omp" && !q.Multi && ompAsk(q, option).AsksOnly(screen)
}

// ProvableChoice says why option of q could never be told on the agent's
// screen, or "" when it can.
func ProvableChoice(agent string, q harness.Question, option string) string {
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
