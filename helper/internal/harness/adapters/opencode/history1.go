package opencode

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// A past message of OpenCode 1.x or Kilo Code, read from the conversation
// after a helper restart: GET /session/{id}/message answers a list of
// {info, parts}, the message and its parts as the stream's message.updated
// and message.part.updated carry them (recorded from OpenCode 1.18.35 and
// Kilo Code 7.8.27, testdata/v1). The items get the ids the stream gives
// them, so a message that is also seen live is one item, and reading the
// past twice adds nothing. Nothing here touches working: what the agent is
// doing now is told by the stream.

// pastMessage maps one message of the conversation's past.
func (e *Events) pastMessage(conv string, raw json.RawMessage) ([]harness.Item, []harness.Op) {
	var m struct {
		Info  json.RawMessage   `json:"info"`
		Parts []json.RawMessage `json:"parts"`
	}
	var p messagePayload
	if json.Unmarshal(raw, &m) != nil || json.Unmarshal(m.Info, &p.Info) != nil || p.Info.ID == "" {
		return nil, nil
	}
	in := p.Info
	if e.main == "" && conv != "" {
		// After a helper restart nothing else has named the conversation.
		e.setMain(conv)
	}
	if conv != e.main || (in.SessionID != "" && in.SessionID != e.main) {
		return nil, nil // another conversation's past is not this chat's
	}
	in.SessionID = e.main
	at := orAt(ms(in.Time.Created), time.Now().UTC())
	if in.Role == "user" {
		return e.pastPrompt(in.ID, in.Agent, at, m.Parts)
	}
	tu, items := e.pastTurn(in.ParentID, at)
	if _, live := e.turns[in.ParentID]; !live {
		e.turns[in.ParentID] = &tu.turn
		defer delete(e.turns, in.ParentID)
	}
	// The message itself: its model, tokens and error, as the stream tells them.
	more, ops := e.messageInfo(json.RawMessage(`{"info":`+string(m.Info)+`}`), at)
	items = append(items, more...)
	items = append(items, e.pastParts(in.ParentID, at, m.Parts)...)
	if end := ms(in.Time.Completed); !end.IsZero() && end.After(tu.ended) {
		tu.ended = end
	}
	return append(items, e.pastTurnItem(in.ParentID, tu)), ops
}

// pastTurn is the turn a past message belongs to, made when its prompt is
// not in the part of the past that was read. The items are the turn's own
// when it is made here.
func (e *Events) pastTurn(id string, at time.Time) (*pastTurn, []harness.Item) {
	if tu := e.past[id]; tu != nil {
		return tu, nil
	}
	tu := e.newPast(id, at)
	return tu, []harness.Item{e.pastTurnItem(id, tu)}
}

func (e *Events) newPast(id string, at time.Time) *pastTurn {
	if len(e.past) > 4096 {
		e.past = map[string]*pastTurn{}
	}
	tu := &pastTurn{turn: turn{session: e.main, started: at, state: harness.StateOK, steps: map[string]bool{}, files: map[string]bool{}}}
	e.past[id] = tu
	return tu
}

// pastTurn is a turn of the past: finished, as far as the past says.
type pastTurn struct {
	turn
	ended time.Time
}

func (e *Events) pastTurnItem(id string, tu *pastTurn) harness.Item {
	var ended *time.Time
	if !tu.ended.IsZero() {
		ended = ptr(tu.ended)
	}
	return e.turnItem(id, &tu.turn, ended)
}

// pastPrompt maps a past prompt: its turn and its text.
func (e *Events) pastPrompt(id, agent string, at time.Time, parts []json.RawMessage) ([]harness.Item, []harness.Op) {
	e.messages[id] = message{role: "user", session: e.main, turn: id}
	if agent != "" {
		e.state["mode"] = agent
	}
	// The stream's own message.updated for this prompt may still come (a
	// prompt typed while the past was being read) and starts the running
	// turn: the past does not close it. The updates a finished prompt gets
	// later carry a summary and start nothing while the agent is idle.
	tu := e.newPast(id, at)
	return append([]harness.Item{e.pastTurnItem(id, tu)}, e.pastParts(id, at, parts)...), nil
}

// pastParts maps the parts of a past message. A text is whole, whatever
// its time says: the agent's next update of it carries the same text.
func (e *Events) pastParts(turnID string, at time.Time, parts []json.RawMessage) []harness.Item {
	var items []harness.Item
	for _, raw := range parts {
		var p partPayload
		if json.Unmarshal([]byte(`{"part":`+string(raw)+`}`), &p) != nil || p.Part.ID == "" {
			continue
		}
		pt := p.Part
		switch pt.Type {
		case "text", "reasoning":
			if pt.Synthetic || pt.Ignored || strings.TrimSpace(pt.Text) == "" {
				continue
			}
			kind := harness.KindAssistant
			switch {
			case pt.Type == "reasoning":
				kind = harness.KindThinking
			case e.messages[pt.MessageID].role == "user":
				kind = harness.KindUser
			}
			start := at
			if pt.Time != nil && pt.Time.Start > 0 {
				start = ms(pt.Time.Start)
			}
			items = append(items, textItem(pt.ID, e.messages[pt.MessageID].turn, "", kind, start, pt.Text, false))
		case "tool", "patch", "compaction":
			more, _ := e.partUpdated(json.RawMessage(`{"part":`+string(raw)+`}`), at)
			items = append(items, more...)
		}
	}
	return items
}
