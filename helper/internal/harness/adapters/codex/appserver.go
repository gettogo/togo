package codex

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source/rpc"
)

// partialEvery bounds streamed updates of one item.
const partialEvery = 250 * time.Millisecond

// AppServer maps the Codex app-server feed. It follows several threads:
// the main thread (the TUI's) and subagent threads, whose items go into the
// subagent's own conversation.
type AppServer struct {
	progress harness.SourceProgress
	env      harness.Env
	cwd      string // the main thread's folder, for relative file paths

	mu    sync.Mutex
	state map[string]string
	main  string
	// mainFresh is the activity time takesMain compares a newly joined thread to.
	mainFresh time.Time
	// follow is the main thread before a helper restart, preferred
	// until a turn moves the chat; saved is the one last remembered
	// (follow.go).
	follow, saved string
	ups           map[string]string // subagent thread -> the thread it was spawned from
	threads       map[string]*threadInfo
	turns         map[string]*turnInfo
	streams       map[string]*stream
	// retries counts a turn's retried errors, for the attempt shown.
	retries map[string]int
	// erred marks turns whose final error is already a notice.
	erred   map[string]bool
	tools   map[string]harness.Item
	started map[string]time.Time
	status  harness.StatusBlock
	planned map[string]time.Time // plan item id -> first time, kept on updates
	kept    kept                 // the last plan and changed files seen, saved (keep.go)
}

type threadInfo struct {
	parent     string // the agent item id of a subagent thread; "" for top level
	top        bool
	agent      harness.Item      // complete stable identity, also used for row updates
	activities map[string]string // last item ID for each of the four activity kinds
}

type turnInfo struct {
	thread  string
	started time.Time
	steps   map[string]bool
	files   map[string]bool
	done    bool
}

type stream struct {
	kind  string
	turn  string
	text  string
	index int64
	last  time.Time
}

// NewAppServer returns a mapper for one session.
func NewAppServer(env harness.Env) *AppServer {
	return &AppServer{
		env:     env,
		follow:  remembered(env),
		saved:   remembered(env),
		state:   map[string]string{"working": "false", "idle": "true"},
		threads: map[string]*threadInfo{},
		turns:   map[string]*turnInfo{},
		streams: map[string]*stream{},
		retries: map[string]int{},
		erred:   map[string]bool{},
		tools:   map[string]harness.Item{},
		started: map[string]time.Time{},
		planned: map[string]time.Time{},
		kept:    loadKept(env),
	}
}

func (a *AppServer) Name() string { return MapperAppServer }

// Map turns one feed record into items and mission ops.
func (a *AppServer) Map(rec harness.Record) ([]harness.Item, []harness.Op) {
	var m msg
	if json.Unmarshal(rec.Data, &m) != nil {
		return nil, nil
	}
	at := rec.At.UTC()
	if at.IsZero() {
		at = time.Now().UTC()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if m.isRequest() {
		return a.request(m, at, rec.RequestOccurrence)
	}
	switch m.Method {
	case rpc.MethodClosed:
		unmarkLive(a.env.SessionID)
		a.state["working"], a.state["idle"] = "false", "true"
		return a.dropQuestions()
	case "thread/resume":
		return a.resumed(m.Params, at)
	case "turn/started":
		return a.turnStarted(m.Params, at)
	case "turn/completed":
		return a.turnCompleted(m.Params, at)
	case "item/started", "item/completed":
		return a.itemEvent(m.Params, at, m.Method == "item/completed")
	case "item/agentMessage/delta":
		return a.delta(m.Params, at, harness.KindAssistant)
	case "item/reasoning/summaryTextDelta":
		return a.delta(m.Params, at, harness.KindThinking)
	case "item/commandExecution/outputDelta":
		return a.output(m.Params, at)
	case "turn/plan/updated":
		return a.planNotice(m.Params, at)
	case "turn/diff/updated":
		return a.diff(m.Params)
	case "thread/tokenUsage/updated":
		return nil, a.tokens(m.Params)
	case "account/rateLimits/updated":
		return nil, a.limits(m.Params)
	case "thread/status/changed":
		return a.threadStatus(m.Params, at)
	case "thread/settings/updated":
		return a.settings(m.Params, at)
	case "thread/compacted":
		return a.compacted(m.Params, at), nil
	case "model/rerouted":
		return a.rerouted(m.Params, at), nil
	case "error":
		return a.errorNotice(m.Params, at), nil
	case "serverRequest/resolved":
		return a.resolved(m.Params, at)
	}
	return nil, nil
}

func (a *AppServer) parentOf(thread string) string {
	if t := a.threads[thread]; t != nil {
		return t.parent
	}
	return ""
}

// setMain follows the top-level thread the TUI shows. It names the
// conversation: another one (a /new or a /resume at the desk, a resume
// from the phone) makes the engine start the chat over on it with a fresh
// mapper; the same thread again (a helper restart) changes nothing.
func (a *AppServer) setMain(thread string) {
	a.main = thread
	a.state["harness_session"] = thread
	a.state[harness.StateConversation] = thread
	a.remember(thread)
}

type resumeResult struct {
	Thread struct {
		ID             string  `json:"id"`
		CreatedAt      int64   `json:"createdAt"`
		ParentThreadID *string `json:"parentThreadId"`
		AgentNickname  *string `json:"agentNickname"`
		AgentRole      *string `json:"agentRole"`
		Name           *string `json:"name"`
		Ephemeral      bool    `json:"ephemeral"`
		Status         struct {
			Type string `json:"type"`
		} `json:"status"`
		Turns []turnPayload `json:"turns"`
	} `json:"thread"`
	Model           string          `json:"model"`
	Cwd             string          `json:"cwd"`
	ReasoningEffort *string         `json:"reasoningEffort"`
	ApprovalPolicy  json.RawMessage `json:"approvalPolicy"`
}

type turnPayload struct {
	ID          string       `json:"id"`
	Items       []threadItem `json:"items"`
	Status      string       `json:"status"`
	StartedAt   int64        `json:"startedAt"`
	CompletedAt int64        `json:"completedAt"`
	Error       *turnError   `json:"error"`
}

// resumed handles the result of joining a thread: thread facts, settings
// and the thread's history so far.
func (a *AppServer) resumed(params json.RawMessage, at time.Time) ([]harness.Item, []harness.Op) {
	var p struct {
		Result resumeResult `json:"result"`
		// Late says the server loaded the thread after the feed first
		// asked: the desk resumed it (rpc.threads).
		Late bool `json:"late"`
	}
	if json.Unmarshal(params, &p) != nil || p.Result.Thread.ID == "" {
		return nil, nil
	}
	markLive(a.env.SessionID, at)
	r := p.Result
	id := r.Thread.ID
	var items []harness.Item
	var ops []harness.Op
	if r.Thread.ParentThreadID == nil || *r.Thread.ParentThreadID == "" {
		a.threads[id] = &threadInfo{top: true}
		moved := p.Late && !r.Thread.Ephemeral && id != a.main
		if !moved && !a.takesMain(r) {
			// Another conversation the server has loaded (the one the
			// desk left by /new or /resume): its history is not this
			// chat's. A turn of its own makes it main (turnStarted).
			return nil, nil
		}
		a.setMain(id)
		a.mainFresh = freshness(r)
		if p.Late {
			a.resumedAtDesk(at)
		}
		if r.Cwd != "" {
			a.cwd = r.Cwd
		}
		a.applySettings(r.Model, r.ReasoningEffort, r.ApprovalPolicy)
		ops = append(ops, a.statusOp())
	} else {
		if a.otherConversation(id, *r.Thread.ParentThreadID) {
			return nil, nil
		}
		x := a.resumedAgent(r, at)
		items = append(items, x)
		ops = append(ops, agentRow(x))
	}
	for _, t := range r.Thread.Turns {
		history, historyOps := a.history(id, t, at)
		items = append(items, history...)
		ops = append(ops, historyOps...)
	}
	return a.withKept(id, r.Thread.Turns, items, ops)
}

// history replays one finished or running turn from a resume result.
func (a *AppServer) history(thread string, t turnPayload, at time.Time) ([]harness.Item, []harness.Op) {
	a.progressTurn(thread, t)
	started := orNow(secs(t.StartedAt), at)
	var ended *time.Time
	if e := secs(t.CompletedAt); !e.IsZero() {
		ended = &e
	}
	w := where{turn: t.ID, parent: a.parentOf(thread), started: started, ended: ended, at: started}
	ti := a.turn(t.ID, thread, started)
	var items []harness.Item
	var ops []harness.Op
	for _, it := range t.Items {
		if it.Type == "subAgentActivity" {
			agents, agentOps := a.activity(it, thread, orNow(ms(it.StartedAtMs), started), orNow(ms(it.CompletedAtMs), orNow(derefTime(ended), at)))
			items, ops = append(items, agents...), append(ops, agentOps...)
			continue
		}
		for _, x := range convert(it, w, true) {
			a.count(ti, &x)
			items = append(items, x)
		}
	}
	items = append(items, a.turnItem(t.ID, ti, t.Status, ended, at))
	ti.done = t.Status != "inProgress"
	items = append(items, a.turnFailure(t, thread, orNow(derefTime(ended), at))...)
	if t.Status == "inProgress" && thread == a.main {
		a.state["turn"] = t.ID
		a.state["working"], a.state["idle"] = "true", "false"
	}
	return items, ops
}

func (a *AppServer) turn(id, thread string, started time.Time) *turnInfo {
	ti := a.turns[id]
	if ti == nil {
		ti = &turnInfo{thread: thread, started: started, steps: map[string]bool{}, files: map[string]bool{}}
		a.turns[id] = ti
		if len(a.turns) > 512 {
			a.trimTurns()
		}
	}
	return ti
}

// trimTurns forgets the oldest finished turns' bookkeeping.
func (a *AppServer) trimTurns() {
	cut := time.Now().Add(-24 * time.Hour)
	for id, t := range a.turns {
		if t.started.Before(cut) {
			delete(a.turns, id)
		}
	}
}

// count makes a tool item's file paths relative to the session folder and
// adds the item to its turn's steps and files.
func (a *AppServer) count(ti *turnInfo, x *harness.Item) {
	if x.Tool == nil {
		return
	}
	for i := range x.Tool.Files {
		x.Tool.Files[i].Path = a.rel(x.Tool.Files[i].Path)
	}
	if ti == nil {
		return
	}
	ti.steps[x.ID] = true
	for _, f := range x.Tool.Files {
		ti.files[f.Path] = true
	}
}

// rel turns an absolute path under the session folder into a relative one.
func (a *AppServer) rel(p string) string {
	for _, root := range []string{a.env.Cwd, a.cwd} {
		if root == "" || !filepath.IsAbs(p) {
			continue
		}
		if r, err := filepath.Rel(root, p); err == nil && !strings.HasPrefix(r, "..") {
			return r
		}
	}
	return p
}

func (a *AppServer) turnItem(id string, ti *turnInfo, status string, ended *time.Time, at time.Time) harness.Item {
	st := runState(status)
	if status == "interrupted" {
		st = harness.StateInterrupted
	}
	body := &harness.TurnBody{State: st, Started: ti.started, Steps: len(ti.steps), FilesChanged: len(ti.files)}
	if st != harness.StateRunning {
		body.Ended = ended
		if body.Ended == nil {
			body.Ended = ptr(at)
		}
	}
	return harness.Item{ID: id, TurnID: id, Parent: a.parentOf(ti.thread), Kind: harness.KindTurn, At: ti.started, Turn: body}
}

func (a *AppServer) turnStarted(params json.RawMessage, at time.Time) ([]harness.Item, []harness.Op) {
	var p struct {
		ThreadID string      `json:"threadId"`
		Turn     turnPayload `json:"turn"`
	}
	if json.Unmarshal(params, &p) != nil || p.Turn.ID == "" {
		return nil, nil
	}
	t := a.threads[p.ThreadID]
	if t != nil && t.top && p.ThreadID != a.main {
		// A top-level thread the server listed started a turn: the desk
		// ran /new or /resume, so it is now the main thread.
		a.setMain(p.ThreadID)
		a.follow = ""
		a.forgetKeptUnless(p.ThreadID)
		// Fresh as of this turn: an older thread the server loads again
		// does not take the chat back.
		a.mainFresh = orNow(secs(p.Turn.StartedAt), at)
	}
	started := orNow(secs(p.Turn.StartedAt), at)
	ti := a.turn(p.Turn.ID, p.ThreadID, started)
	if t == nil && p.ThreadID != a.main {
		// A thread the server has not described yet: a subagent's turn can
		// start before its spawn completes. Only the thread's resume result
		// says whether it has a parent (resumed, which also takes a new
		// top-level thread as main); until then nothing of it is drawn.
		return nil, nil
	}
	if p.ThreadID == a.main {
		a.progressTurn(p.ThreadID, p.Turn)
		a.state["turn"] = p.Turn.ID
		a.state["working"], a.state["idle"] = "true", "false"
	}
	return []harness.Item{a.turnItem(p.Turn.ID, ti, "inProgress", nil, at)}, nil
}

func (a *AppServer) turnCompleted(params json.RawMessage, at time.Time) ([]harness.Item, []harness.Op) {
	var p struct {
		ThreadID string      `json:"threadId"`
		Turn     turnPayload `json:"turn"`
	}
	if json.Unmarshal(params, &p) != nil || p.Turn.ID == "" {
		return nil, nil
	}
	ti := a.turn(p.Turn.ID, p.ThreadID, orNow(secs(p.Turn.StartedAt), at))
	var ended *time.Time
	if e := secs(p.Turn.CompletedAt); !e.IsZero() {
		ended = &e
	}
	if p.ThreadID == a.main {
		a.state["working"], a.state["idle"] = "false", "true"
	}
	ti.done = true
	delete(a.retries, p.Turn.ID)
	// The turn is over: its asks and approvals ended with it and can no
	// longer be answered. Another turn's open requests are untouched.
	// They close before the turn's own end, the way a resolved line does:
	// the run's end then finds no request open on it and lands at once.
	closed, closeOps := a.dropTurnQuestions(p.Turn.ID)
	// A subagent's own state comes from its collab call, not from the end
	// of one of its turns.
	items := make([]harness.Item, 0, 2+len(closed))
	items = append(items, closed...)
	items = append(items, a.turnItem(p.Turn.ID, ti, p.Turn.Status, ended, at))
	items = append(items, a.turnFailure(p.Turn, p.ThreadID, orNow(derefTime(ended), at))...)
	return items, closeOps
}

// turnFailure is the error notice of a failed turn, from the turn's own
// error, unless the error notification that comes just before
// turn/completed on a live thread already said it; on a resumed thread's
// history it is the only record of the failure.
func (a *AppServer) turnFailure(t turnPayload, thread string, at time.Time) []harness.Item {
	if t.Status != "failed" || a.erred[t.ID] {
		delete(a.erred, t.ID)
		return nil
	}
	e := turnError{}
	if t.Error != nil {
		e = *t.Error
	}
	x := errorItem(e, t.ID, false, 0, at)
	x.Parent = a.parentOf(thread)
	return []harness.Item{x}
}

func derefTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

type itemParams struct {
	Item        threadItem `json:"item"`
	ThreadID    string     `json:"threadId"`
	TurnID      string     `json:"turnId"`
	StartedAtMs int64      `json:"startedAtMs"`
	DoneAtMs    int64      `json:"completedAtMs"`
}

func (a *AppServer) itemEvent(params json.RawMessage, at time.Time, final bool) ([]harness.Item, []harness.Op) {
	var p itemParams
	if json.Unmarshal(params, &p) != nil || p.Item.ID == "" {
		return nil, nil
	}
	id := p.Item.ID
	if p.ThreadID == a.main {
		a.progress = harness.SourceProgress{Conversation: a.main, Native: p.TurnID, Item: id}
	}
	started := a.started[id]
	if !final {
		started = orNow(ms(p.StartedAtMs), orNow(ms(p.Item.StartedAtMs), at))
		a.started[id] = started
	}
	if started.IsZero() {
		started = orNow(ms(p.Item.StartedAtMs), at)
	}
	w := where{turn: p.TurnID, parent: a.parentOf(p.ThreadID), started: started, at: started}
	if final {
		e := orNow(ms(p.DoneAtMs), orNow(ms(p.Item.CompletedAtMs), at))
		w.ended = &e
		delete(a.started, id)
		delete(a.streams, id)
	}
	if p.Item.Type == "subAgentActivity" {
		return a.activity(p.Item, p.ThreadID, started, orNow(derefTime(w.ended), started))
	}
	ti := a.turns[p.TurnID]
	items := convert(p.Item, w, final)
	for i := range items {
		a.count(ti, &items[i])
		x := items[i]
		if x.Tool != nil {
			if final {
				delete(a.tools, x.ID)
			} else {
				a.tools[x.ID] = x
			}
		}
	}
	var ops []harness.Op
	if p.Item.Type == "collabAgentToolCall" {
		ag, agOps := a.collab(p.Item, p.ThreadID, at)
		items = append(items, ag...)
		ops = append(ops, agOps...)
	}
	return items, ops
}
