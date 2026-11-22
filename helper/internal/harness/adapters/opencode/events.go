package opencode

import (
	"encoding/json"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source/httpsrc"
)

// Events maps OpenCode's /event stream. The server serves every session of
// its project; the mapper follows the TUI's session (the main one: the one
// the user last prompted or selected) and its subagent sessions, whose items
// go into the subagent's own conversation.
type Events struct {
	env harness.Env

	mu        sync.Mutex
	state     map[string]string
	main      string
	lost      bool // the stream came back: the next sign of a running turn says so
	sessions  map[string]*session
	messages  map[string]message
	parts     map[string]*part
	turns     map[string]*turn
	open      map[string]harness.Item // questions and permissions not yet answered
	tools     map[string]harness.Item // tool items by call id, for permission waits
	waits     map[string]string       // request id -> call id of the tool waiting on it
	retries   map[string]int          // turn id -> attempts of its retry notice
	closed    map[string]bool         // the last turns closed, so a late update of their prompt opens none
	closedIDs []string
	planFirst map[string]time.Time
	kids      childSet             // every session reported with a parent (children.go)
	ctx       contextState         // how full the context window is (context.go)
	past      map[string]*pastTurn // turns of the conversation's past, by prompt id (history1.go)
	pastOpen  string               // the past's turn still running, if any (history1.go)
}

type session struct {
	parent string // agent item id of a subagent session
	title  string
	agent  harness.Item
}

type message struct {
	role    string
	session string
	turn    string
}

type part struct {
	kind  string
	turn  string
	sess  string
	text  string
	start time.Time
	last  time.Time
}

type turn struct {
	session string
	started time.Time
	state   string
	steps   map[string]bool
	files   map[string]bool
}

// NewEvents returns a mapper for one session.
func NewEvents(env harness.Env) *Events {
	return &Events{env: env, state: map[string]string{"working": "false", "idle": "true"},
		sessions: map[string]*session{}, messages: map[string]message{}, parts: map[string]*part{},
		turns: map[string]*turn{}, open: map[string]harness.Item{}, tools: map[string]harness.Item{}, waits: map[string]string{}, retries: map[string]int{}, closed: map[string]bool{},
		planFirst: map[string]time.Time{}, past: map[string]*pastTurn{}}
}

func (e *Events) Name() string { return MapperEvents }

// State reports harness_session, model ("provider/model"), model_ref (the
// picker's id), provider, model_id, mode (the agent), turn, working, idle.
func (e *Events) State() map[string]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make(map[string]string, len(e.state))
	for k, v := range e.state {
		out[k] = v
	}
	return out
}

type event struct {
	Type       string          `json:"type"`
	Properties json.RawMessage `json:"properties"`
	// A past message, read from the conversation (history1.go): its type
	// is historyMessage, and Data is {info, parts}.
	Conversation string          `json:"conversation"`
	Data         json.RawMessage `json:"data"`
}

func (e *Events) Map(rec harness.Record) ([]harness.Item, []harness.Op) {
	var ev event
	if json.Unmarshal(rec.Data, &ev) != nil || ev.Type == "" {
		return nil, nil
	}
	at := rec.At
	if at.IsZero() {
		at = time.Now()
	}
	at = at.UTC()
	e.mu.Lock()
	defer e.mu.Unlock()
	p := ev.Properties
	switch ev.Type {
	case historyMessage:
		return e.pastMessage(ev.Conversation, ev.Data)
	case "session.created", "session.updated":
		return e.sessionInfo(p, at)
	case "tui.session.select":
		var s struct {
			SessionID string `json:"sessionID"`
		}
		if json.Unmarshal(p, &s) == nil && s.SessionID != "" {
			e.setMain(s.SessionID)
		}
	case "message.updated":
		return e.messageInfo(p, at)
	case "message.part.updated":
		return e.partUpdated(p, at)
	case "message.part.delta":
		return e.partDelta(p, at)
	case "session.status":
		return e.sessionStatus(p, at)
	case "session.idle":
		var s struct {
			SessionID string `json:"sessionID"`
		}
		json.Unmarshal(p, &s)
		return e.idle(s.SessionID, at)
	case "session.diff":
		return nil, e.diff(p)
	case "todo.updated":
		return e.todos(p, at)
	case "question.asked":
		return e.question(p, at)
	case "question.replied", "question.rejected", "permission.replied":
		return e.answered(ev.Type, p)
	case "permission.asked":
		return e.permission(p, at)
	case httpsrc.Reconnected:
		e.lostTrack()
		return e.dropOpen()
	case "session.compacted":
		var s struct {
			SessionID string `json:"sessionID"`
		}
		json.Unmarshal(p, &s)
		if s.SessionID == e.main {
			return []harness.Item{e.notice("compacted-"+strconv.FormatInt(at.UnixMilli(), 10), e.state["turn"], "", at, "info", harness.NoticeCompacted, "Context compacted")}, nil
		}
	case "session.error":
		return e.sessionError(p, at), nil
	}
	return nil, nil
}

func (e *Events) setMain(id string) {
	if e.main != "" && id != e.main {
		// Another conversation: what the last one was doing says nothing
		// about this one, and its end would never come.
		e.state["working"], e.state["idle"] = "false", "true"
		delete(e.state, "turn")
		e.tools, e.waits, e.lost = map[string]harness.Item{}, map[string]string{}, false
		e.resetContext()
		e.past, e.pastOpen = map[string]*pastTurn{}, ""
	}
	e.main = id
	e.state["harness_session"] = id
	// Another one (the TUI switched session, a resume) makes the engine
	// start the chat over on it with a fresh mapper; the same one again
	// changes nothing.
	e.state[harness.StateConversation] = id
}

func (e *Events) parentOf(sess string) string {
	if s := e.sessions[sess]; s != nil {
		return s.parent
	}
	return ""
}

// follows reports whether a session's events belong to this conversation.
func (e *Events) follows(sess string) bool {
	return sess != "" && (sess == e.main || e.parentOf(sess) != "")
}

type sessionPayload struct {
	Info struct {
		ID       string `json:"id"`
		ParentID string `json:"parentID"`
		Title    string `json:"title"`
		Agent    string `json:"agent"`
		Model    *struct {
			ID         string `json:"id"`
			ProviderID string `json:"providerID"`
		} `json:"model"`
		Time struct {
			Created int64 `json:"created"`
		} `json:"time"`
	} `json:"info"`
}

func (e *Events) sessionInfo(raw json.RawMessage, at time.Time) ([]harness.Item, []harness.Op) {
	var p sessionPayload
	if json.Unmarshal(raw, &p) != nil || p.Info.ID == "" {
		return nil, nil
	}
	in := p.Info
	if in.ParentID == "" {
		if e.main == "" {
			e.setMain(in.ID)
		}
		if in.ID == e.main {
			if in.Model != nil && in.Model.ID != "" {
				e.setModel(in.Model.ProviderID, in.Model.ID)
			}
			if in.Agent != "" {
				e.state["mode"] = in.Agent
			}
		}
		return nil, nil
	}
	e.kids.add(in.ID)
	if !e.follows(in.ParentID) {
		return nil, nil
	}
	s := e.sessions[in.ID]
	if s == nil {
		s = &session{parent: "agent-" + in.ID}
		e.sessions[in.ID] = s
	}
	if in.Title == s.title {
		return nil, nil
	}
	s.title = in.Title
	name := in.Title
	if name == "" {
		name = "Subagent"
	}
	started := orAt(ms(in.Time.Created), at)
	x := harness.Item{ID: s.parent, Parent: e.parentOf(in.ParentID), Kind: harness.KindAgent, At: started,
		Agent: &harness.AgentBody{AgentID: in.ID, Name: truncate(name, harness.MaxTitle), Role: in.Agent, State: harness.StateRunning, Started: started}}
	if s.agent.Agent != nil {
		x.At, x.Agent.Started, x.Agent.State = s.agent.At, s.agent.Agent.Started, s.agent.Agent.State
	}
	s.agent = x
	return []harness.Item{x}, []harness.Op{agentRow(x)}
}

func agentRow(x harness.Item) harness.Op {
	row := harness.Row{ID: x.Agent.AgentID, Title: x.Agent.Name, Subtitle: x.Agent.Role, State: x.Agent.State,
		Started: ptr(x.Agent.Started), Open: &harness.Open{Kind: harness.OpenChat, Ref: x.ID},
		Actions: []harness.ActionRef{{ID: harness.ActionStop, Label: "Stop", Role: harness.RoleDestructive}}}
	return harness.Op{Op: harness.OpUpsert, Section: harness.SectionAgents, Row: &row}
}

func (e *Events) setModel(provider, model string) {
	e.state["model"] = provider + "/" + model
	e.state["provider"], e.state["model_id"] = provider, model
	e.state["model_ref"] = modelRef(provider, model)
}

type messagePayload struct {
	Info struct {
		ID         string `json:"id"`
		Role       string `json:"role"`
		SessionID  string `json:"sessionID"`
		ParentID   string `json:"parentID"`
		ModelID    string `json:"modelID"`
		ProviderID string `json:"providerID"`
		Agent      string `json:"agent"`
		Mode       string `json:"mode"`
		// Summary is on the updates a user message gets after its prompt
		// started the turn; the first update of a prompt has none.
		Summary json.RawMessage `json:"summary"`
		Tokens  *tokenCounts    `json:"tokens"`
		Time    struct {
			Created   int64 `json:"created"`
			Completed int64 `json:"completed"`
		} `json:"time"`
		Error *struct {
			Name string `json:"name"`
			Data struct {
				Message    string `json:"message"`
				StatusCode int    `json:"statusCode"`
			} `json:"data"`
		} `json:"error"`
	} `json:"info"`
}

func (e *Events) messageInfo(raw json.RawMessage, at time.Time) ([]harness.Item, []harness.Op) {
	var p messagePayload
	if json.Unmarshal(raw, &p) != nil || p.Info.ID == "" {
		return nil, nil
	}
	in := p.Info
	if in.Role == "user" && in.SessionID != e.main && e.parentOf(in.SessionID) == "" && !e.kids.has(in.SessionID) {
		// A prompt in another top-level session: the TUI switched to it.
		e.setMain(in.SessionID)
	}
	if !e.follows(in.SessionID) {
		return nil, nil
	}
	t := in.ID
	if in.Role != "user" {
		t = in.ParentID
	}
	e.messages[in.ID] = message{role: in.Role, session: in.SessionID, turn: t}
	if len(e.messages) > 4096 {
		e.messages = map[string]message{in.ID: e.messages[in.ID]}
	}
	if in.SessionID == e.main {
		if in.ProviderID != "" && in.ModelID != "" {
			e.setModel(in.ProviderID, in.ModelID)
		}
		if a := in.Agent; a != "" {
			e.state["mode"] = a
		}
	}
	if in.Role == "user" {
		if _, ok := e.turns[in.ID]; ok || e.closed[in.ID] {
			return nil, nil
		}
		if len(in.Summary) > 0 && e.state["working"] != "true" {
			// A later update of a prompt this mapper did not see start (it
			// started after the turn): not a new prompt, and nothing
			// would close its turn.
			return nil, nil
		}
		tu := &turn{session: in.SessionID, started: orAt(ms(in.Time.Created), at), state: harness.StateRunning,
			steps: map[string]bool{}, files: map[string]bool{}}
		e.turns[in.ID] = tu
		if in.SessionID == e.main {
			e.state["turn"] = in.ID
			e.state["working"], e.state["idle"] = "true", "false"
		}
		return []harness.Item{e.turnItem(in.ID, tu, nil)}, nil
	}
	ops := e.usage(in.SessionID, in.ID, in.ProviderID, in.ModelID, in.Tokens)
	if in.Error == nil {
		return nil, ops
	}
	tu := e.turns[t]
	if in.Error.Name == "MessageAbortedError" {
		if tu != nil {
			tu.state = harness.StateInterrupted
		}
		return []harness.Item{e.notice("aborted-"+in.ID, t, e.parentOf(in.SessionID), at, "info", harness.NoticeInterrupted, "Interrupted")}, ops
	}
	if tu != nil {
		tu.state = harness.StateFailed
	}
	return []harness.Item{e.noticeBody("error-"+t, t, e.parentOf(in.SessionID), at,
		errorBody(in.Error.Name, in.Error.Data.StatusCode, in.Error.Data.Message))}, ops
}

// noticeBody is a notice item with a ready body (an error notice).
func (e *Events) noticeBody(id, turn, parent string, at time.Time, b *harness.NoticeBody) harness.Item {
	return harness.Item{ID: id, TurnID: turn, Parent: parent, Kind: harness.KindNotice, At: at, Notice: b}
}

func (e *Events) turnItem(id string, tu *turn, ended *time.Time) harness.Item {
	return harness.Item{ID: id, TurnID: id, Parent: e.parentOf(tu.session), Kind: harness.KindTurn, At: tu.started,
		Turn: &harness.TurnBody{State: tu.state, Started: tu.started, Ended: ended, Steps: len(tu.steps), FilesChanged: len(tu.files)}}
}

func (e *Events) notice(id, turn, parent string, at time.Time, level, code, text string) harness.Item {
	return harness.Item{ID: id, TurnID: turn, Parent: parent, Kind: harness.KindNotice, At: at,
		Notice: &harness.NoticeBody{Level: level, Code: code, Text: truncate(text, 400)}}
}

func (e *Events) sessionStatus(raw json.RawMessage, at time.Time) ([]harness.Item, []harness.Op) {
	var p struct {
		SessionID string `json:"sessionID"`
		Status    struct {
			Type    string `json:"type"`
			Attempt int    `json:"attempt"`
			Message string `json:"message"`
		} `json:"status"`
	}
	if json.Unmarshal(raw, &p) != nil || !e.follows(p.SessionID) {
		return nil, nil
	}
	switch p.Status.Type {
	case "busy":
		if p.SessionID == e.main {
			e.state["working"], e.state["idle"] = "true", "false"
		}
	case "idle":
		return e.idle(p.SessionID, at)
	case "retry":
		if p.Status.Message == "Reconnected" {
			return nil, nil // Kilo: the network came back, the call runs again
		}
		// One notice per turn, updated on each attempt.
		t := e.state["turn"]
		e.retries[t] = max(p.Status.Attempt, 1)
		return []harness.Item{e.noticeBody("retry-"+t, t, e.parentOf(p.SessionID), at,
			retryBody("", 0, p.Status.Message, p.Status.Attempt))}, nil
	case "offline":
		// Kilo: the provider call failed to connect; Kilo waits for the
		// network and tries again ({"type":"offline","message":"Connection
		// refused"}, Kilo 7.8.27).
		t := e.state["turn"]
		return []harness.Item{e.noticeBody("offline-"+t, t, e.parentOf(p.SessionID), at,
			retryBody("provider.transport", 0, p.Status.Message, 0))}, nil
	}
	return nil, nil
}

// idle ends the session's running turns. A subagent session going idle
// also ends its agent.
func (e *Events) idle(sess string, at time.Time) ([]harness.Item, []harness.Op) {
	if !e.follows(sess) {
		return nil, nil
	}
	if sess == e.main {
		e.state["working"], e.state["idle"] = "false", "true"
		e.lost = false
	}
	ids := make([]string, 0, len(e.turns))
	for id, tu := range e.turns {
		if tu.session == sess && tu.state != "" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	items := e.flushParts(sess)
	for _, id := range ids {
		tu := e.turns[id]
		if tu.state == harness.StateRunning {
			tu.state = harness.StateOK
		}
		if n := e.retries[id]; n > 0 {
			delete(e.retries, id)
			if tu.state == harness.StateOK {
				items = append(items, recoveredNotice("retry-"+id, id, e.parentOf(sess), at, n))
			}
		}
		items = append(items, e.turnItem(id, tu, ptr(at)))
		e.closeTurn(id)
	}
	s := e.sessions[sess]
	if s == nil || s.agent.Agent == nil || s.agent.Agent.State != harness.StateRunning {
		return items, nil
	}
	x := s.agent
	body := *x.Agent
	body.State, body.Ended = harness.StateOK, ptr(at)
	x.Agent = &body
	s.agent = x
	return append(items, x), []harness.Op{agentRow(x)}
}

// maxClosed is how many closed turns are remembered by id.
const maxClosed = 256

// closeTurn forgets a turn that ended. Its id is kept for a while: OpenCode
// updates a user message again after its turn, and that is not a prompt.
func (e *Events) closeTurn(id string) {
	delete(e.turns, id)
	e.closed[id] = true
	e.closedIDs = append(e.closedIDs, id)
	if len(e.closedIDs) > maxClosed {
		delete(e.closed, e.closedIDs[0])
		e.closedIDs = e.closedIDs[1:]
	}
}

// lostTrack forgets whether the main session's turn runs: the stream that
// came back may have missed its end (session.idle, an execution's end),
// and a "working" kept from before would hold the done back for good. The
// pane decides until the next event says otherwise.
func (e *Events) lostTrack() {
	if e.state["working"] == "true" {
		e.state["working"], e.state["idle"] = "false", "true"
	}
	e.lost = true
}

// running notes a part, tool or text update of a turn that is still going:
// after a reconnect it is the first sign the turn kept running while the
// stream was down, so the session is working again.
func (e *Events) running(sess string) {
	if e.lost && sess == e.main {
		e.state["working"], e.state["idle"] = "true", "false"
		e.lost = false
	}
}
