package codex

import (
	"crypto/rand"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source/rpc"
)

// replyIDs names the native ask across connections. A replay can have a
// new RPC id, occurrence and arrival time. Multiple approvals of one item
// can have separate approval ids. Without an item or approval id, keep
// the same kind of ask in that turn behind the same fence.
type replyIDs struct {
	ThreadID   string `json:"threadId"`
	TurnID     string `json:"turnId"`
	ItemID     string `json:"itemId"`
	ApprovalID string `json:"approvalId"`
}

func (p replyIDs) identity(method string) string {
	b, _ := json.Marshal([5]string{method, p.ThreadID, p.TurnID, p.ItemID, p.ApprovalID})
	return string(b)
}

// request handles a server request: questions become question items and
// needs rows; approval requests mark their tool waiting (the approval
// itself reaches the phone through the PermissionRequest hook).
func (a *AppServer) request(m msg, at time.Time, occurrence string) ([]harness.Item, []harness.Op) {
	key := rpc.RequestKey(m.ID)
	if occurrence == "" {
		// A recording has no live runner. Still distinguish repeated asks.
		occurrence = rand.Text()
	}
	switch m.Method {
	case "item/tool/requestUserInput":
		return a.question(key, m.Params, at, occurrence)
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "item/permissions/requestApproval":
		var p struct {
			replyIDs
			Reason             string            `json:"reason"`
			AvailableDecisions []json.RawMessage `json:"availableDecisions"`
		}
		if json.Unmarshal(m.Params, &p) != nil {
			return nil, nil
		}
		// A decision is a name, or an object for the amendment kinds
		// ({"acceptWithExecpolicyAmendment": {...}}); only names are offered.
		var decisions []string
		for _, raw := range p.AvailableDecisions {
			var d string
			if json.Unmarshal(raw, &d) == nil {
				decisions = append(decisions, d)
			}
		}
		var items []harness.Item
		x, ok := a.tools[p.ItemID]
		if ok && x.Tool != nil && x.TurnID == p.TurnID {
			body := *x.Tool
			body.State = harness.StateWaiting
			x.Tool = &body
			a.tools[p.ItemID] = x
			items = append(items, x)
		}
		if m.Method == "item/permissions/requestApproval" {
			if q, ok := a.permissions(key, m.Params, at, occurrence); ok {
				q.Question.ReplyIdentity = p.identity(m.Method)
				q.Question.Inspection = profileInspection(m.Params)
				items = append(items, q)
			}
			return items, nil
		}
		target := a.targetFor(p.ThreadID, p.TurnID, p.ItemID, m.Method, m.Params)
		if q, ok := a.approval(key, m.Method, x, ok && x.Tool != nil && x.TurnID == p.TurnID && target != nil, p.ThreadID, p.TurnID, p.Reason, decisions, at, occurrence); ok {
			q.Question.ReplyIdentity = p.identity(m.Method)
			q.Question.Inspection = target
			items = append(items, q)
		}
		return items, nil
	case "mcpServer/elicitation/request":
		var p struct {
			ThreadID string `json:"threadId"`
			TurnID   string `json:"turnId"`
			Server   string `json:"serverName"`
		}
		json.Unmarshal(m.Params, &p)
		text := "An MCP server is asking for input in the terminal"
		if p.Server != "" {
			text = p.Server + " is asking for input in the terminal"
		}
		return []harness.Item{notice(key, p.TurnID, at, "warning", harness.NoticeMode, text)}, nil
	}
	return nil, nil
}

type userInput struct {
	replyIDs
	Questions []struct {
		ID       string `json:"id"`
		Header   string `json:"header"`
		Question string `json:"question"`
		IsOther  bool   `json:"isOther"`
		IsSecret bool   `json:"isSecret"`
		Options  []struct {
			Label       string `json:"label"`
			Description string `json:"description"`
		} `json:"options"`
	} `json:"questions"`
}

// Codex takes one reply keyed by question ID. A private field, a
// question beyond the display limit or an ambiguous key rules out the
// whole reply, even when the submitted fields alone would fit.
func (p userInput) answerable() bool {
	if len(p.Questions) == 0 || len(p.Questions) > harness.MaxQuestions {
		return false
	}
	seen := make(map[string]bool, len(p.Questions))
	for _, q := range p.Questions {
		if q.IsSecret || q.ID == "" || seen[q.ID] {
			return false
		}
		seen[q.ID] = true
	}
	return true
}

func (a *AppServer) question(key string, params json.RawMessage, at time.Time, occurrence string) ([]harness.Item, []harness.Op) {
	var p userInput
	if json.Unmarshal(params, &p) != nil || len(p.Questions) == 0 {
		return nil, nil
	}
	shown := min(len(p.Questions), harness.MaxQuestions)
	qs := make([]harness.Question, 0, shown)
	for _, q := range p.Questions[:shown] {
		hq := harness.Question{ID: q.ID, Header: q.Header, Prompt: q.Question, Secret: q.IsSecret}
		if !q.IsSecret {
			hq.AllowText = q.IsOther || len(q.Options) == 0
			for _, o := range q.Options {
				hq.Options = append(hq.Options, harness.Choice{ID: o.Label, Label: o.Label, Detail: o.Description})
			}
		}
		qs = append(qs, hq)
	}
	x := harness.Item{ID: key, TurnID: p.TurnID, Parent: a.parentOf(p.ThreadID), Kind: harness.KindQuestion, At: at,
		Question: &harness.QuestionBody{Questions: qs, ReplyIdentity: p.identity("item/tool/requestUserInput")}}
	title := qs[0].Header
	if title == "" {
		title = qs[0].Prompt
	}
	row := harness.Row{ID: key, Title: truncate(title, harness.MaxTitle), Subtitle: truncate(qs[0].Prompt, harness.MaxTitle),
		State: harness.StateWaiting, Started: ptr(at)}
	if !p.answerable() {
		x.Question.Answerable = ptr(false)
		row.Open = &harness.Open{Kind: harness.OpenTerminal, Ref: a.env.SessionID}
	} else {
		row.Actions = []harness.ActionRef{{ID: harness.ActionAnswer, Label: "Answer", Role: harness.RolePrimary}}
	}
	x.Question.Occurrence = occurrence
	a.tools[key] = x // kept until resolved
	return []harness.Item{x}, []harness.Op{{Op: harness.OpUpsert, Section: harness.SectionNeeds, Row: &row}}
}

// Approval decisions the app-server takes (CommandExecutionApprovalDecision
// and FileChangeApprovalDecision, 0.167): the request may list the ones
// available; without the list these three are offered.
var approvalDecisions = []struct{ id, label string }{
	{"accept", "Yes, proceed"},
	{"acceptForSession", "Yes, and don't ask again this session"},
	{"decline", "No, and tell Codex what to do differently"},
}

// approval turns a command or file-change approval request into a
// question item: one question whose options are the decisions, answered
// over the same request (rpc_reply) with {"decision": id}. Approve is
// accept, deny is decline, so the engine offers it on the Lock Screen too.
func (a *AppServer) approval(key, method string, tool harness.Item, hasTool bool, threadID, turnID, reason string, available []string, at time.Time, occurrence string) (harness.Item, bool) {
	prompt := "Would you like to run the following command?"
	header := "Command"
	if method == "item/fileChange/requestApproval" {
		prompt, header = "Would you like to make the following edits?", "Edits"
	}
	if reason != "" {
		prompt = truncate(reason, harness.MaxTitle)
	}
	allowed := map[string]bool{}
	for _, d := range available {
		allowed[d] = true
	}
	q := harness.Question{ID: "decision", Header: header, Prompt: prompt}
	for _, d := range approvalDecisions {
		if len(allowed) > 0 && !allowed[d.id] {
			continue
		}
		q.Options = append(q.Options, harness.Choice{ID: d.id, Label: d.label})
	}
	if len(q.Options) < 2 {
		return harness.Item{}, false
	}
	if hasTool && tool.Tool != nil && tool.Tool.Subject != nil {
		q.Options[0].Detail = tool.Tool.Subject.Text
	}
	body := &harness.QuestionBody{Questions: []harness.Question{q}}
	for _, o := range q.Options {
		switch o.ID {
		case "accept":
			body.Approve = o.ID
		case "decline":
			body.Deny = o.ID
		}
	}
	x := harness.Item{ID: key, TurnID: turnID, Parent: a.parentOf(threadID), Kind: harness.KindQuestion, At: at, Question: body}
	x.Question.Occurrence = occurrence
	a.tools[key] = x // kept until resolved
	return x, true
}

// permissionDecisions are the answers to a permissions request
// (item/permissions/requestApproval, 0.167): grant what it asks for this
// turn or the rest of the session, or grant nothing.
var permissionDecisions = []struct{ id, label string }{
	{"accept", "Yes, allow this turn"},
	{"acceptForSession", "Yes, allow for this session"},
	{"decline", "No, keep the sandbox"},
}

// permissions turns a request for more sandbox permissions (network
// access, extra readable or writable paths: the request_permissions tool)
// into a question answered over the same request: answerPermissions
// grants the profile asked for, scoped to the turn or session, or an empty
// one. The first option's detail says what is asked.
func (a *AppServer) permissions(key string, params json.RawMessage, at time.Time, occurrence string) (harness.Item, bool) {
	var p struct {
		ThreadID    string  `json:"threadId"`
		TurnID      string  `json:"turnId"`
		Reason      *string `json:"reason"`
		Permissions struct {
			Network *struct {
				Enabled *bool `json:"enabled"`
			} `json:"network"`
			FileSystem *struct {
				Read  []string `json:"read"`
				Write []string `json:"write"`
			} `json:"fileSystem"`
		} `json:"permissions"`
	}
	if json.Unmarshal(params, &p) != nil {
		return harness.Item{}, false
	}
	var asks []string
	if n := p.Permissions.Network; n != nil && n.Enabled != nil && *n.Enabled {
		asks = append(asks, "network access")
	}
	if fs := p.Permissions.FileSystem; fs != nil {
		if len(fs.Write) > 0 {
			asks = append(asks, "write "+strings.Join(fs.Write, ", "))
		}
		if len(fs.Read) > 0 {
			asks = append(asks, "read "+strings.Join(fs.Read, ", "))
		}
	}
	prompt := "Codex asks for more permissions"
	if len(asks) > 0 {
		prompt = "Codex asks for " + strings.Join(asks, "; ")
	}
	q := harness.Question{ID: "decision", Header: "Permissions", Prompt: truncate(prompt, harness.MaxTitle)}
	for _, d := range permissionDecisions {
		q.Options = append(q.Options, harness.Choice{ID: d.id, Label: d.label})
	}
	if p.Reason != nil && *p.Reason != "" {
		q.Options[0].Detail = *p.Reason
	}
	body := &harness.QuestionBody{Questions: []harness.Question{q}, Approve: "accept", Deny: "decline"}
	x := harness.Item{ID: key, TurnID: p.TurnID, Parent: a.parentOf(p.ThreadID), Kind: harness.KindQuestion, At: at, Question: body}
	x.Question.Occurrence = occurrence
	a.tools[key] = x // kept until resolved
	return x, true
}

// resolved closes a question answered here or at the desk.
func (a *AppServer) resolved(params json.RawMessage, at time.Time) ([]harness.Item, []harness.Op) {
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(params, &p) != nil || len(p.RequestID) == 0 {
		return nil, nil
	}
	key := rpc.RequestKey(p.RequestID)
	x, ok := a.tools[key]
	if !ok || x.Question == nil {
		return nil, nil
	}
	delete(a.tools, key)
	body := *x.Question
	body.Answered = map[string][]string{}
	for _, q := range body.Questions {
		body.Answered[q.ID] = []string{}
	}
	x.Question = &body
	if body.Approve != "" {
		// An approval question had no row of its own (the engine's stands).
		return []harness.Item{x}, nil
	}
	return []harness.Item{x}, []harness.Op{{Op: harness.OpRemove, Section: harness.SectionNeeds, ID: key}}
}

// dropQuestions closes every open question when the connection ends: the
// server requests behind them went with it, so they can no longer be
// answered here, and a later request may reuse their ids.
func (a *AppServer) dropQuestions() ([]harness.Item, []harness.Op) {
	return a.dropTurnQuestions("")
}

// dropTurnQuestions closes the open questions of the turn named, or every
// open question when turn is empty (the connection ended). The requests
// behind a finished turn's questions ended with the turn, so they can no
// longer be answered here; another turn's open requests are untouched.
func (a *AppServer) dropTurnQuestions(turn string) ([]harness.Item, []harness.Op) {
	var items []harness.Item
	var ops []harness.Op
	for _, key := range sortedKeys(a.tools) {
		x := a.tools[key]
		if x.Question == nil || (turn != "" && x.TurnID != turn) {
			continue
		}
		delete(a.tools, key)
		body := *x.Question
		// Losing the connection ends the live reply route, but only the
		// server resolving the request or ending its turn proves it closed.
		body.ReplyDisconnected = turn == ""
		body.Answered = map[string][]string{}
		for _, q := range body.Questions {
			body.Answered[q.ID] = []string{}
		}
		x.Question = &body
		items = append(items, x)
		ops = append(ops, harness.Op{Op: harness.OpRemove, Section: harness.SectionNeeds, ID: key})
	}
	return items, ops
}

func sortedKeys(m map[string]harness.Item) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
