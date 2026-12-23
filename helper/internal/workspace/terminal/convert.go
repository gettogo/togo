package terminal

import (
	"cmp"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// This file turns what the engine published into the store's parts. It
// reads what the adapter's mappers already decided: a turn item is a run,
// an approval or question item is a request, every other item a message.
// It never looks at the agent's records itself.

// textChoice is the choice that stands for a typed reply to a question
// that takes text: the contract's way to say a choice accepts text.
const textChoice = "text"

// terminalChoice stands for an approval whose choices are not known: it
// can only be answered in the terminal, and no answer is sent for it.
const terminalChoice = "terminal"

// terminalOnly is the response mode of a request only the terminal can
// answer.
const terminalOnly = "terminal"

// runOf reads a turn of the main conversation as a run. Subagents' turns
// are not the conversation's runs: a stop or an answer goes to the agent
// the terminal shows.
func runOf(it harness.Item) (store.RunUpdate, bool) {
	if it.Kind != harness.KindTurn || it.Turn == nil || it.Parent != "" {
		return store.RunUpdate{}, false
	}
	native := it.TurnID
	if native == "" {
		native = it.ID
	}
	u := store.RunUpdate{Native: native, StartedAt: it.Turn.Started}
	if u.StartedAt.IsZero() {
		u.StartedAt = it.At
	}
	switch it.Turn.State {
	case harness.StateRunning:
		u.Phase = "running"
	case harness.StateWaiting:
		u.Phase = "waiting"
	case harness.StateOK, harness.StateIdle:
		u.Phase = "completed"
	case harness.StateFailed, harness.StateDenied:
		u.Phase, u.Reason = "failed", it.Turn.State
	case harness.StateCancelled, harness.StateInterrupted:
		u.Phase, u.Reason = "stopped", it.Turn.State
	default:
		u.Phase = "unknown"
	}
	if u.Phase != "running" && u.Phase != "waiting" {
		u.EndedAt = u.StartedAt
		if e := it.Turn.Ended; e != nil && !e.IsZero() {
			u.EndedAt = *e
		}
	}
	if u.StartedAt.IsZero() {
		return store.RunUpdate{}, false
	}
	return u, true
}

// askTerminal is said of a request with nothing here to answer it with.
const askTerminal = "This can only be answered in the terminal."

// request is a question or approval read from an item, with what the
// workspace can not do with it.
type request struct {
	updates []store.RequestUpdate
	// route is the definition a live hook or server must be able to take.
	// A lone free-text reply also needs this evidence.
	route *workspace.Form
	// move lets an open request change run: only when its run ended.
	move bool
	// unanswerable says why an answer cannot be offered for it, when one
	// cannot.
	unanswerable string
}

// approvalRequest reads an approval item. The approval store holds what
// it asks, or held it when the request was first seen (prior); the item
// says whether it closed. ok is false when the item is not a request with
// choices: a question item stands for it, or nothing to choose is known.
func approvalRequest(it harness.Item, a wire.Approval, known bool, prior *store.RequestUpdate, cwd string) (request, bool) {
	ap := it.Approval
	if ap == nil || ap.Owner != "" || ap.RequestID == "" {
		return request{}, false
	}
	open := store.RequestUpdate{RunNative: it.TurnID, Native: ap.RequestID, ResponseMode: "live", State: "open"}
	var r request
	switch {
	case !known && prior != nil:
		open = *prior
		open.State = "open"
	case known:
		asked := Asked(a, cwd)
		open.Question, open.Action, open.Choices, open.ExpiresAt = asked.Question, asked.Action, asked.Choices, asked.ExpiresAt
		switch {
		case a.Answerable != nil && !*a.Answerable:
			r.unanswerable = typedNotTaken
		case a.Source != wire.SourceAsk:
			// Answered with keys typed into the agent's dialog.
			r.unanswerable, _ = TypedOffer(a)
		}
	}
	if open.Question == "" {
		open.Question = "Approval"
	}
	if len(open.Choices) == 0 {
		// Nothing to choose is known: still a request, never left out,
		// with the one thing a person can do, which is to answer it in
		// the terminal.
		if !known && prior == nil && ap.Resolved != "" {
			return request{}, false
		}
		open.Choices = []workspace.Choice{store.TerminalChoice}
		open.ResponseMode = terminalOnly
		r.unanswerable = askTerminal
	}
	if r.unanswerable != "" {
		// Nothing sent from here would be taken as things are.
		open.ResponseMode = terminalOnly
	}
	r.updates = []store.RequestUpdate{open}
	if ap.Resolved != "" {
		closed := open
		switch ap.Resolved {
		case wire.ResolutionExpired:
			closed.State = "expired"
		case "phone", "desk":
			closed.State = "answered"
		default:
			closed.State = "cancelled"
		}
		r.updates = append(r.updates, closed)
	}
	return r, true
}

// Asked is what an approval asks, as its request records it.
func Asked(a wire.Approval, cwd string) store.RequestUpdate {
	var u store.RequestUpdate
	u.Question = a.Title
	if a.Detail != nil && *a.Detail != "" {
		u.Question += "\n" + *a.Detail
	}
	u.Action = approvalAction(a, cwd)
	if d, ok := provenCommand(a); ok {
		// Read whole off the dialog: not the preview the subject is.
		source := wire.SourceDialog
		if named(a.Inspection, d.command) {
			source = wire.SourceHook
		}
		u.Question = a.Title + "\n" + d.command
		u.Action = workspace.Action{Kind: wire.SubjectCommand, Target: folder(cwd), Command: d.command, Source: source}
		u.Picks = wholeOptions(a.Options)
	}
	if a.Change != "" {
		// A file's change, as drawn in the dialog, named by the agent.
		u.Question = a.Title + "\n\n" + a.Change
	}
	for _, o := range a.Options {
		u.Choices = append(u.Choices, workspace.Choice{ID: strconv.Itoa(o.N), Label: o.Label, Role: choiceRole(o.Role)})
	}
	if a.AllowText {
		yes := true
		u.Choices = append(u.Choices, workspace.Choice{ID: textChoice, Label: "Reply", AcceptsText: &yes})
	}
	u.Choices = u.Action.Offered(u.Choices)
	if a.ExpiresAt != nil {
		u.ExpiresAt = a.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	return u
}

func approvalAction(a wire.Approval, cwd string) workspace.Action {
	if i := a.Inspection; i != nil {
		action := workspace.Action{Kind: i.Kind, Source: i.Source, OmittedBytes: i.OmittedBytes, Redacted: i.Redacted}
		switch i.Kind {
		case wire.SubjectCommand:
			action.Target, action.Command = folder(cwd), i.Text
		case wire.SubjectFile, wire.SubjectURL, wire.SubjectText:
			action.Target = i.Text
		default:
			return workspace.Action{Kind: "approval", Target: folder(cwd)}
		}
		return action
	}
	// Older approvals have no inspection. Keep their previous summary
	// without claiming where it came from or that it is complete.
	if a.Change != "" {
		return workspace.Action{Kind: wire.SubjectFile, Target: a.Path}
	}
	if s := a.Subject; s != nil && s.Text != "" {
		switch s.Kind {
		case wire.SubjectCommand:
			// The whole command when the agent named it, not only the
			// first line the subject holds.
			return workspace.Action{Kind: "command", Target: folder(cwd), Command: cmp.Or(a.Command, s.Text)}
		case wire.SubjectFile, wire.SubjectURL:
			return workspace.Action{Kind: s.Kind, Target: s.Text}
		}
	}
	return workspace.Action{Kind: "approval", Target: folder(cwd)}
}

// questionRequest keeps the whole ask beside the first field shown to
// older clients. An invalid definition must not cost the rest of a reading.
func questionRequest(it harness.Item, cwd string) (request, bool) {
	q := it.Question
	if q == nil || len(q.Questions) == 0 {
		return request{}, false
	}
	first := q.Questions[0]
	open := store.RequestUpdate{RunNative: it.TurnID, Native: it.ID, Occurrence: q.Occurrence, ResponseMode: "live", State: "open",
		Question: first.Prompt, Action: QuestionAction(q.Inspection, cwd)}
	if strings.TrimSpace(open.Question) == "" {
		open.Question = first.Header
	}
	if strings.TrimSpace(open.Question) == "" {
		open.Question = "Question"
	}
	form := QuestionForm(q.Questions)
	if form != nil {
		open.Choices = displayChoices(form.Questions[0])
		if NeedsForm(form) {
			open.Form = form
		}
	}
	permission := q.Approve != "" || q.Deny != ""
	if permission && open.Form == nil {
		for i := range open.Choices {
			open.Choices[i].Role = permissionRole(q, open.Choices[i].ID)
		}
	}
	open.Choices = open.Action.Offered(open.Choices)
	var r request
	switch {
	case form == nil:
		r.unanswerable = askTerminal
	case open.Action.Hidden():
		r.unanswerable = "This request is hidden because it holds a secret. Look at it and answer it in the terminal."
	case !open.Action.Whole() && (open.Form != nil || len(open.Choices) == 0):
		// Neither a form nor words can be only a deny.
		r.unanswerable = "Part of this request is not shown here. Look at it and answer it in the terminal."
	case open.Form != nil || first.AllowText && len(first.Options) == 0:
		r.route = form
		r.unanswerable = askTerminal
	case len(open.Choices) == 0:
		r.unanswerable = "The agent offered no choice to answer with. Answer it in the terminal."
	case q.Answerable != nil && !*q.Answerable:
		r.unanswerable = "The agent does not take an answer to this from here. Answer it in the terminal."
	}
	if len(open.Choices) == 0 {
		open.Choices = []workspace.Choice{store.TerminalChoice}
	}
	if r.unanswerable != "" {
		// Nothing about it changes on its own: only the terminal answers it.
		open.ResponseMode = terminalOnly
	}
	r.updates = []store.RequestUpdate{open}
	if len(q.Answered) > 0 {
		// The item is the agent's record of the answer. It names a choice
		// only when it holds one value for a single question; who chose
		// it is never said.
		closed := open
		closed.State = "answered"
		if open.Form != nil {
			closed.Answers = observedAnswers(open.Form, q)
			if closed.Answers != nil {
				closed.Decision = "answered"
			}
		} else if form != nil {
			closed.Decision, closed.ChoiceID = answeredWith(q, open.Choices)
		}
		r.updates = append(r.updates, closed)
	}
	return r, true
}

// permissionRole is what choice id of permission q does.
func permissionRole(q *harness.QuestionBody, id string) string {
	switch id {
	case q.Approve:
		return workspace.RoleAllow
	case q.Deny:
		return workspace.RoleDeny
	}
	return workspace.RoleOther
}

func choiceRole(role string) string {
	switch role {
	case wire.RoleApprove, wire.RoleApproveAlways:
		return workspace.RoleAllow
	case wire.RoleDeny:
		return workspace.RoleDeny
	}
	return workspace.RoleOther
}

// keysRequest is questionRequest for the agent: a question OMP's keys
// cannot answer, or a plan of Claude Code's, says so, and is never offered
// to be refused later.
func keysRequest(agent string, it harness.Item, cwd string) (request, bool) {
	r, ok := questionRequest(it, cwd)
	switch q := it.Question; {
	case !ok:
		return r, ok
	case agent == "claude" && (q.Approve != "" || q.Deny != "") && !q.Questions[0].AllowText:
		// The menu of ExitPlanMode: no hook takes its answer.
		r.unanswerable = typedPlan
	case agent == "omp" && !FormAvailable(agent, QuestionForm(q.Questions)):
		r.unanswerable = typedOMPOne
		if len(q.Questions) == 1 && q.Questions[0].AllowText && oneList(q.Questions[0]) {
			// One list, but not every choice of it can be told.
			r.unanswerable = typedOMPApart
		}
	case CommandAsk(agent, r.updates[0].Action) && r.updates[0].Form == nil:
		r.pick(typable(agent, r.updates[0].Choices))
		return r, ok
	case answeredWithKeys(agent) && (q.Approve != "" || q.Deny != ""):
		// A plan or a change to a file: its question alone does not say
		// what is allowed.
		r.unanswerable = typedKind
	case answeredWithKeys(agent) && !FormAvailable(agent, QuestionForm(q.Questions)):
		r.unanswerable = cmp.Or(refusedAsks[agent], typedKeyedAsk)
	default:
		r.pick(onePicks(agent, QuestionForm(q.Questions)))
		return r, ok
	}
	for i := range r.updates {
		r.updates[i].ResponseMode = terminalOnly
	}
	return r, ok
}

// answeredWith reads the decision and the choice from a question item's
// record of its answer. A permission was allowed or denied where the
// agent's record says so (Decided) or the answer is the very option named
// to allow or deny it; any other question, and any other choice, was
// answered. A typed reply is the text choice. Nothing is
// guessed: several questions or values, or one the request does not offer,
// name no choice, and without a choice there is no decision either.
func answeredWith(q *harness.QuestionBody, choices []workspace.Choice) (decision, choice string) {
	if len(q.Questions) != 1 {
		return "", ""
	}
	vals := q.Answered[q.Questions[0].ID]
	if len(vals) != 1 || vals[0] == "" {
		return "", ""
	}
	for _, c := range choices {
		if c.ID == vals[0] && c.ID != textChoice {
			choice = c.ID
		}
	}
	if choice == "" && q.Questions[0].AllowText {
		choice = textChoice
	}
	switch {
	case q.Decided == harness.DecidedDenied && choice != q.Deny && choice != textChoice,
		q.Decided == harness.DecidedAllowed && choice == q.Deny:
		// The text of a rejection can read like an option that allows.
		return q.Decided, ""
	case q.Decided != "":
		return q.Decided, choice
	case choice == "":
		return "", ""
	case q.Deny != "" && choice == q.Deny:
		return "denied", choice
	case q.Approve != "" && choice == q.Approve:
		return "allowed", choice
	}
	// Any other choice of a permission may allow or deny: it is named, and
	// what it decided is not guessed.
	return "answered", choice
}

func folder(cwd string) string {
	if b := filepath.Base(cwd); b != "" && b != "." && b != string(filepath.Separator) {
		return b
	}
	return "terminal"
}

// messageOf reads an item as a message. key is the agent's own id for it.
func messageOf(it harness.Item, key, request string) store.SourceMessage {
	m := store.SourceMessage{Key: key, Author: "agent", State: messageState(it), RunNative: it.TurnID, At: it.At}
	if it.Kind == harness.KindUser {
		m.Author = "user"
	}
	if request != "" {
		m.RequestNative = request
	}
	c := it
	// The engine numbers items afresh in every helper process, so its
	// sequence would rewrite every entry after a restart. The store's
	// position is the order; the item keeps a constant one.
	c.Seq = 1
	m.Item = &c
	return m
}

func messageState(it harness.Item) string {
	switch it.Kind {
	case harness.KindAssistant:
		if it.Assistant != nil && it.Assistant.Partial {
			return "streaming"
		}
	case harness.KindThinking:
		if it.Thinking != nil && it.Thinking.Partial {
			return "streaming"
		}
	case harness.KindTool:
		if t := it.Tool; t != nil {
			switch t.State {
			case harness.StateRunning, harness.StateWaiting:
				return "streaming"
			case harness.StateInterrupted, harness.StateCancelled:
				return "interrupted"
			}
		}
	}
	return "complete"
}
