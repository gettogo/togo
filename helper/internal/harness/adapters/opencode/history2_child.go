package opencode

import (
	"encoding/json"

	"github.com/gettogo/togo/helper/internal/harness"
)

// historyInfo is the record type of the conversation's own session object
// (GET /api/session/{id}, testdata/v2/2.2.5-session-busy.json), read after
// its messages.
const historyInfo = "session.info"

// child2 is a session of GET /api/session?parentID= (children.json).
type child2 struct {
	ID       string `json:"id"`
	ParentID string `json:"parentID"`
	Title    string `json:"title"`
	Agent    string `json:"agent"`
	Outcome  string `json:"outcome"`
	Time     struct {
		Created int64 `json:"created"`
		Updated int64 `json:"updated"`
		Busy    int64 `json:"busy"`
		Idle    int64 `json:"idle"`
	} `json:"time"`
}

// pastChild maps a child session of the conversation read from its past: the
// subagent's item, as session.created gives it on the stream, running when
// the session went busy after it last went idle (the children source tells
// it the same way). Its messages follow, and then the same record again,
// which settles the child (settle).
func (e *Events2) pastChild(conv string, raw json.RawMessage) ([]harness.Item, []harness.Op) {
	var c child2
	if json.Unmarshal(raw, &c) != nil || c.ID == "" || conv == "" || conv != e.main || c.ParentID != conv {
		return nil, nil
	}
	if e.children[c.ID] != nil {
		return e.settle(c.ID, c)
	}
	e.kids.add(c.ID)
	at := ms(c.Time.Created).UTC()
	name := c.Title
	if name == "" {
		name = "Subagent"
	}
	body := &harness.AgentBody{AgentID: c.ID, Name: truncate(name, harness.MaxTitle), Role: c.Agent, State: harness.StateOK, Started: at}
	if c.Time.Busy > c.Time.Idle {
		body.State = harness.StateRunning
	} else if end := max(c.Time.Idle, c.Time.Updated); end > 0 {
		body.Ended = ptr(ms(end).UTC())
	}
	x := harness.Item{ID: "agent-" + c.ID, Parent: e.parent(conv), Kind: harness.KindAgent, At: at, Agent: body}
	e.children[c.ID] = &session{parent: x.ID, title: c.Title, agent: x}
	return []harness.Item{x}, []harness.Op{agentRow(x)}
}

// pastSession maps the conversation's own session object. Its title is the
// conversation's: a resumed chat not renamed since has it only here.
func (e *Events2) pastSession(conv string, raw json.RawMessage) ([]harness.Item, []harness.Op) {
	var c child2
	if json.Unmarshal(raw, &c) != nil || conv == "" {
		return nil, nil
	}
	// A form may precede the first message. Only the saved chat's own
	// session object can name it then, never a request or a child.
	if (e.main == "" || e.flagMain) && c.ID == conv && c.ParentID == "" {
		e.setMain(conv)
	}
	if conv != e.main {
		return nil, nil
	}
	// A reconnect asks whether a live turn ended. A different session
	// or an object with only creation times cannot settle that turn.
	if e.lost && (c.ID != conv || c.Time.Busy <= 0 && c.Time.Idle <= 0) {
		return nil, nil
	}
	if c.ID == "" || c.ID == conv {
		e.state["title"] = ownTitle(c.Title)
	}
	return e.settle(conv, c)
}

// settle ends what the past left open in a session the server says is not
// running: it went idle after it last went busy. A prompt with no idle
// marker after it is then not a turn that runs (the server stopped in the
// middle of it, or the end was not written), and a subagent shown as
// running is done. A session that is running keeps its open turn: the
// stream ends it.
func (e *Events2) settle(sess string, c child2) ([]harness.Item, []harness.Op) {
	if c.Time.Busy > c.Time.Idle {
		// HTTP can overtake the stream. The session is busy, but only
		// ordered stream activity can tell which execution is running.
		if e.lost && sess == e.main {
			e.state["working"], e.state["idle"] = "true", "false"
		}
		return nil, nil
	}
	p := e.pastOf(sess)
	if e.lost && e.turns[p.turn] == nil {
		// The past was read long ago and its open turn, if any, has ended
		// since. The one that runs now ended while the stream was down.
		p.turn = e.turnOf[sess]
	}
	at := p.last
	if end := max(c.Time.Idle, c.Time.Updated); end > 0 {
		at = ms(end).UTC()
	}
	return e.pastEnd(sess, "settled-"+sess, c.Outcome, at)
}
