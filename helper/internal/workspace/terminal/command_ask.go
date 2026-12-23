package terminal

import (
	"regexp"
	"slices"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// Some agents record a command prompt themselves, as a question with the
// whole command, and draw it in their dialog too. The request is then the
// question, and the dialog, as the approval store read it, is where its
// answer is typed: only while it draws the very command recorded.

// CommandAsk reports whether action is such a question of agent's.
func CommandAsk(agent string, action workspace.Action) bool {
	return commandDialogs[agent] != nil && action.Kind == "question" && action.SubjectKind != ""
}

// wordsRow is a choice that opens a field for words instead of answering.
var wordsRow = regexp.MustCompile(`(?i)\bfeedback\b`)

// onlyTaken are the choices taken of an agent whose others cannot be
// told or said here. Goose's dialog was recorded with the cursor on these
// two and no other, so no key is seen to reach the rest. Vibe's lasting
// choices allow every command of the pattern in the dialog's title, which
// is not compared with its record.
var onlyTaken = map[string][]string{
	"goose": {"Allow", "Deny"},
	"vibe":  {"Allow once", "Deny"},
}

// typable are the choices of agent's command prompt that its dialog takes
// from here: never words, nor the row that asks for them.
func typable(agent string, choices []workspace.Choice) []string {
	var ids []string
	for _, c := range choices {
		if only := onlyTaken[agent]; only != nil && !slices.Contains(only, c.Label) {
			continue
		}
		if (c.AcceptsText == nil || !*c.AcceptsText) && !wordsRow.MatchString(c.Label) {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

// pick says that only the choices ids are taken for r.
func (r *request) pick(ids []string) {
	for i := range r.updates {
		r.updates[i].Picks = ids
	}
}

// questionRequest is keysRequest for the conversation, which can look at
// the dialog that stands for the question.
func (c *conv) questionRequest(it harness.Item, src approvals) (request, bool) {
	r, ok := keysRequest(c.agent, it, c.cwd)
	if !ok || r.unanswerable != "" || !CommandAsk(c.agent, r.updates[0].Action) {
		return r, ok
	}
	a, known := src.lookup(c.session, it.Question.RequestID)
	if r.unanswerable = c.undrawn(r.updates[0], a, known); r.unanswerable != "" {
		for i := range r.updates {
			r.updates[i].ResponseMode = terminalOnly
		}
	}
	return r, ok
}

// undrawn says why the dialog a cannot take the answer to u.
func (c *conv) undrawn(u store.RequestUpdate, a wire.Approval, known bool) string {
	if u.Action.SubjectKind != wire.SubjectCommand {
		return typedKind
	}
	if !known {
		return typedUnread
	}
	d, why := askDialog(u.Action, a)
	switch {
	case why != "":
		return why
	case !sameFolder(d.folder, c.cwd):
		return typedFolder
	}
	for _, choice := range u.Choices {
		if slices.Contains(u.Picks, choice.ID) && optionOf(a, choice.Label) == 0 {
			return typedOMPAlike
		}
	}
	return ""
}

// askDialog reads the dialog a, which must draw the command of action.
func askDialog(action workspace.Action, a wire.Approval) (drawnCommand, string) {
	switch {
	case a.Source == wire.SourceAsk || a.Snippet == "":
		return drawnCommand{}, typedUnread
	case a.Answerable != nil && !*a.Answerable:
		return drawnCommand{}, typedNotTaken
	case action.Source != wire.SourceHook || action.Redacted || action.OmittedBytes != 0:
		return drawnCommand{}, typedUnknown
	}
	d, why := readDialog(a.Agent, a.Snippet)
	if why == "" && d.command != action.Command {
		return drawnCommand{}, typedUnknown
	}
	return d, why
}

// optionOf is the number of the one option of a that reads label, or 0.
func optionOf(a wire.Approval, label string) int {
	n := 0
	for _, o := range a.Options {
		if !sameWords(o.Label, label) {
			continue
		}
		if n != 0 {
			return 0
		}
		n = o.N
	}
	return n
}

// DialogAnswer is the option of dialog a that answers request o with
// choice, or why it cannot.
func DialogAnswer(o store.OpenRequest, a wire.Approval, choice string) (int, string) {
	if _, why := askDialog(o.Action, a); why != "" {
		return 0, why
	}
	for _, c := range o.Choices {
		if c.ID == choice {
			if n := optionOf(a, c.Label); n != 0 {
				return n, ""
			}
		}
	}
	return 0, typedOMPAlike
}

// DrawsTheSame reports whether p, on screen now, is dialog a unchanged:
// its command, where it runs and its options in their order.
func DrawsTheSame(a wire.Approval, p detect.Prompt) bool {
	return SameDialog(a, p) && slices.EqualFunc(a.Options, p.Options, func(x, y wire.Option) bool { return x.N == y.N && sameWords(x.Label, y.Label) })
}

// NotRead is why a question whose dialog was not read yet is not answered.
const NotRead = typedUnread
