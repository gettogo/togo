package terminal

import (
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/gettogo/togo/helper/internal/detect"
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
	typedNotYet = "it is answered with keys in the terminal, which the workspace does not type for this agent yet"
	typedKind   = "the workspace types answers only to an agent's command prompts so far; answer it in the terminal"
	typedPart   = "the command is not shown whole on the screen; answer it in the terminal"
	typedUnread = "the prompt has not been read from the screen since the helper started; it can be answered once it is"
)

// TypedOffer says why an answer is not typed into the dialog approval a
// stands for, or "" when it is. lasting is set when nothing about the
// request will change that, so only the terminal can answer it.
func TypedOffer(a wire.Approval) (why string, lasting bool) {
	switch {
	case a.Answerable != nil && !*a.Answerable:
		return "the terminal does not take an answer from here yet", false
	case a.Agent != "claude":
		return typedNotYet, false
	case a.Subject == nil || a.Subject.Kind != wire.SubjectCommand || len(a.Options) == 0:
		// Claude Code's file edits and plan approvals have no recorded
		// screen of a current version, and a prompt with no command read
		// from it looks the same for every command.
		return typedKind, true
	case a.Snippet == "":
		return typedUnread, false
	}
	if s, ok := detect.WholeSubject(a.Snippet); !ok || !sameWords(s.Text, a.Subject.Text) {
		return typedPart, true
	}
	return "", false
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
	if o.Question != u.Question || o.ExpiresAt != u.ExpiresAt || !reflect.DeepEqual(o.Choices, u.Choices) ||
		o.Action.Kind != u.Action.Kind || o.Action.Command != u.Action.Command {
		return false
	}
	switch u.Action.Kind {
	case "command", "approval":
		return true
	}
	return o.Action.Target == u.Action.Target
}

// ShowsAsked reports whether a capture of the pane shows what the request
// o records, beyond the prompt's fingerprint: the command whole and on its
// own, and the same choices in the same order.
func ShowsAsked(o store.OpenRequest, p detect.Prompt, screen string) bool {
	s, ok := detect.WholeSubject(screen)
	if !ok || o.Action.Kind != "command" || s.Kind != wire.SubjectCommand || !sameWords(s.Text, o.Action.Command) {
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

// sameWords compares two texts word by word: a redraw at another width
// moves line breaks, never words.
func sameWords(a, b string) bool {
	return slices.Equal(strings.Fields(a), strings.Fields(b))
}
