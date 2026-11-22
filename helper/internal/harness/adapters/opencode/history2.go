package opencode

import (
	"encoding/json"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// historyMessage is the record type of a message read from the
// conversation's past (the adapter's `history`): the messages route gives
// each message whole, where the event stream gave it piece by piece. The
// items are built with the ids the stream's events give them, so a message
// that is also seen live is one item, not two.
const historyMessage = "session.message"

// historyChild is the record type of a child session (a subagent) read
// from the conversation's past: a session of GET /api/session?parentID=
// (testdata/v2/children.json). Its own messages follow it, as
// historyMessage records of its conversation.
const historyChild = "session.child"

// message2 is a message of GET /api/session/{id}/message (2.2.5): a user
// prompt, an assistant message with its parts, or a marker (idle and the
// rest), which carries nothing the chat shows.
type message2 struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Text string `json:"text"`
	// Model and Tokens are the assistant message's own.
	Model  json.RawMessage `json:"model"`
	Tokens json.RawMessage `json:"tokens"`
	Time   struct {
		Created   int64 `json:"created"`
		Completed int64 `json:"completed"`
	} `json:"time"`
	// Outcome is an idle marker's: how the turn that ended there ended.
	Outcome string `json:"outcome"`
	Content []struct {
		Type  string `json:"type"`
		Text  string `json:"text"`
		ID    string `json:"id"`
		Name  string `json:"name"`
		State struct {
			Status   string          `json:"status"`
			Input    json.RawMessage `json:"input"`
			Content  []content2      `json:"content"`
			Error    *error2         `json:"error"`
			Metadata json.RawMessage `json:"metadata"`
		} `json:"state"`
		Time struct {
			Created   int64 `json:"created"`
			Completed int64 `json:"completed"`
		} `json:"time"`
	} `json:"content"`
}

// past2 is where the past of one session (the conversation, or a child's)
// stands: the turn the messages read so far are in, and the time of the last.
type past2 struct {
	turn string
	last time.Time
}

// pastOf is the past of a session; a session's turns are rebuilt from its
// messages as the live stream tells them: a turn begins at the prompt that
// starts it (named after it, as the stream's inbox names it) and ends at
// the idle marker the server writes when the execution ends. A turn with
// no idle marker after it is still running: the stream's execution end
// finds it among the running turns and closes it.
func (e *Events2) pastOf(sess string) *past2 {
	if e.pasts == nil {
		e.pasts = map[string]*past2{}
	}
	p := e.pasts[sess]
	if p == nil {
		if len(e.pasts) > maxChildren {
			e.pasts = map[string]*past2{}
		}
		p = &past2{}
		e.pasts[sess] = p
	}
	return p
}

// pastBegin gives the turn a message of the past belongs to, opening one
// named id when none is running. A prompt typed while a turn runs joins it,
// as it does on the stream.
func (e *Events2) pastBegin(sess, id string, at time.Time) (string, []harness.Item) {
	p := e.pastOf(sess)
	if p.turn != "" && e.turns[p.turn] != nil {
		return p.turn, nil
	}
	tu := &turn{session: sess, started: at, state: harness.StateRunning, steps: map[string]bool{}, files: map[string]bool{}}
	e.turns[id] = tu
	e.turnOf[sess] = id
	p.turn = id
	if sess == e.main {
		e.state["turn"] = id
		e.state["working"], e.state["idle"] = "true", "false"
	}
	return id, []harness.Item{e.turnItem(id, tu, nil)}
}

// pastEnd closes the running turn of a session at an idle marker, and the
// session's agent when it is a subagent still shown as running. The marker
// says how the execution ended (recorded: succeeded, interrupted). An
// interrupted turn says so, as the stream's end of it does.
func (e *Events2) pastEnd(sess, marker, outcome string, at time.Time) ([]harness.Item, []harness.Op) {
	p := e.pastOf(sess)
	state := harness.StateOK
	switch outcome {
	case "failed":
		state = harness.StateFailed
	case "interrupted":
		state = harness.StateInterrupted
	}
	var items []harness.Item
	var ops []harness.Op
	if tu := e.turns[p.turn]; tu != nil {
		id := p.turn
		p.turn = ""
		tu.state = state
		delete(e.turns, id)
		delete(e.turnOf, sess)
		if sess == e.main {
			e.state["working"], e.state["idle"] = "false", "true"
		}
		items = append(e.flushTexts(sess), e.turnItem(id, tu, ptr(at)))
		if state == harness.StateInterrupted {
			items = append(items, e.notice("interrupted-"+marker, id, sess, at, "info", harness.NoticeInterrupted, "Interrupted"))
		}
	}
	if c := e.children[sess]; c != nil && c.agent.Agent != nil && c.agent.Agent.State == harness.StateRunning {
		x := c.agent
		body := *x.Agent
		body.State, body.Ended = state, ptr(at)
		x.Agent = &body
		c.agent = x
		items = append(items, x)
		ops = append(ops, agentRow(x))
	}
	return items, ops
}

// pastMessage maps one message of the conversation's past, or of a child
// session's.
func (e *Events2) pastMessage(conv string, raw json.RawMessage) ([]harness.Item, []harness.Op) {
	var m message2
	if json.Unmarshal(raw, &m) != nil || m.ID == "" {
		return nil, nil
	}
	if conv != "" && conv != e.main && (e.main == "" || e.flagMain) && e.children[conv] == nil {
		// The past being read is the conversation the chat shows: after a
		// helper restart nothing else has named it yet, and after a move
		// the fresh mapper starts on the launch flag's (`--session`, the
		// conversation the phone last resumed), which the terminal may
		// have left. Once a message or an event named the conversation,
		// another one's past is not this chat's.
		e.setMain(conv)
	}
	if conv != e.main && e.children[conv] == nil {
		return nil, nil
	}
	parent := e.parent(conv)
	at := ms(m.Time.Created).UTC()
	p := e.pastOf(conv)
	p.last = at
	switch m.Type {
	case "idle":
		return e.pastEnd(conv, m.ID, m.Outcome, at)
	case "user":
		id, items := e.pastBegin(conv, "turn-"+m.ID, at)
		if m.Text == "" {
			return items, nil
		}
		return append(items, textItem(m.ID, id, parent, harness.KindUser, at, m.Text, false)), nil
	case "assistant":
		id, items := e.pastBegin(conv, "turn-"+m.ID, at)
		tu := e.turns[id]
		// A message with no completed time is still being made: its text is
		// partial and kept, so the stream's deltas and its end apply.
		making := m.Time.Completed == 0
		texts, thoughts := 0, 0
		for _, c := range m.Content {
			switch c.Type {
			case "text", "reasoning":
				kind, tid := harness.KindAssistant, textID("session.text", m.ID, texts)
				if c.Type == "reasoning" {
					kind, tid = harness.KindThinking, textID("session.reasoning", m.ID, thoughts)
					thoughts++
				} else {
					texts++
				}
				partial := making && c.Time.Completed == 0
				if partial {
					// Kept even when empty (a part just opened): the stream's
					// deltas of it apply to it.
					e.texts[tid] = &part{kind: kind, turn: id, sess: conv, text: c.Text, start: at}
				}
				if c.Text == "" {
					continue
				}
				items = append(items, textItem(tid, id, parent, kind, at, c.Text, partial))
			case "tool":
				if c.ID == "" {
					continue
				}
				x := e.pastTool(conv, id, parent, m, c.ID, c.Name, c.Time.Created, c.Time.Completed, c.State.Status, c.State.Input, c.State.Content, c.State.Error, c.State.Metadata)
				if tu != nil {
					tu.steps[x.ID] = true
					for _, f := range x.Tool.Files {
						tu.files[f.Path] = true
					}
				}
				items = append(items, x)
			}
		}
		var ops []harness.Op
		var ref modelRef2
		if len(m.Model) > 0 && json.Unmarshal(m.Model, &ref) == nil {
			ops = e.usage2(conv, m.ID, ref.ProviderID, ref.ID, tokensOf(m.Tokens))
		}
		return items, ops
	}
	return nil, nil
}

// pastTool maps one tool part of a past assistant message.
func (e *Events2) pastTool(conv, turnID, parent string, m message2, id, name string, created, completed int64, status string, input json.RawMessage, content []content2, failure *error2, metadata json.RawMessage) harness.Item {
	st := toolState{Status: status, Metadata: metadata, Output: contentText(content)}
	// A call still streaming holds its input as text, not yet an object.
	if len(input) > 0 && input[0] == '{' {
		st.Input = input
	}
	if st.Status == "streaming" {
		st.Status = "running"
	}
	if failure != nil {
		st.Error = errText(failure)
	}
	st.Time.Start, st.Time.End = created, completed
	if st.Time.Start == 0 {
		st.Time.Start = m.Time.Created
	}
	if st.Time.End == 0 && st.Status != "running" {
		// A settled call with no end time ended with its message.
		st.Time.End = max(m.Time.Completed, st.Time.Start)
	}
	x := toolItemIn(e.env.Cwd, id, "", name, st, turnID, parent, ms(st.Time.Start).UTC())
	if x.Tool.State == harness.StateRunning {
		// The stream's later events of the call find it as it was.
		e.tools[id] = x
		if len(st.Input) > 0 {
			e.inputs[id] = st.Input
		}
	}
	return x
}

// child2 is a session of GET /api/session?parentID= (children.json).
type child2 struct {
	ID       string `json:"id"`
	ParentID string `json:"parentID"`
	Title    string `json:"title"`
	Agent    string `json:"agent"`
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
// it the same way). Its messages follow.
func (e *Events2) pastChild(conv string, raw json.RawMessage) ([]harness.Item, []harness.Op) {
	var c child2
	if json.Unmarshal(raw, &c) != nil || c.ID == "" || conv == "" || conv != e.main || c.ParentID != conv || e.children[c.ID] != nil {
		return nil, nil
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
