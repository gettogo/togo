package terminal

import (
	"context"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// A helper that starts again does not know which requests the last one
// left open in the record, and so could never close them. Before it first
// brings a session's requests in line, it reads them back: the store's
// open requests of the session's conversations, each with the message
// that carries it, which names the agent's id for it and its turn.

// recoverScan bounds how far back the messages of a conversation are read
// for the message of an open request.
const recoverScan = 2000

// reader is the part of the store a starting helper reads back from.
type reader interface {
	Snapshot(ctx context.Context, req store.SnapshotRequest) (workspace.Page, error)
	History(ctx context.Context, req store.HistoryRequest) (workspace.Page, error)
}

// recoverOpen reads back the open requests of every conversation of the
// session. It reports false when the store could not be read; the session
// is then read back again later and nothing is closed meanwhile.
func (t *Terminal) recoverOpen(ctx context.Context, rd reader, s *sessionState) bool {
	convs := map[string]bool{}
	var open []*workspace.Request
	page := ""
	for {
		p, err := rd.Snapshot(ctx, store.SnapshotRequest{Page: page, Recent: 1})
		if err != nil {
			return false
		}
		for _, it := range p.Items {
			switch v := it.(type) {
			case *workspace.Conversation:
				if v.SessionID == s.id {
					convs[v.ID] = true
				}
			case *workspace.Request:
				open = append(open, v)
			}
		}
		if p.Next == "" {
			break
		}
		page = p.Next
	}
	wanted := map[string]map[string]*workspace.Request{}
	for _, q := range open {
		if convs[q.ConversationID] {
			if wanted[q.ConversationID] == nil {
				wanted[q.ConversationID] = map[string]*workspace.Request{}
			}
			wanted[q.ConversationID][q.ID] = q
		}
	}
	for id, reqs := range wanted {
		if !t.recoverConv(ctx, rd, s, id, reqs) {
			return false
		}
	}
	return true
}

// recoverConv finds the messages of a conversation's open requests, newest
// first, and records each request as open in this process.
func (t *Terminal) recoverConv(ctx context.Context, rd reader, s *sessionState, id string, reqs map[string]*workspace.Request) bool {
	c := t.convs[id]
	if c == nil {
		c = newConv(id, s.id, "", t.feed)
		c.created, c.availability = true, "offline"
		t.convs[id] = c
	}
	before := ""
	for scanned := 0; scanned < recoverScan && len(reqs) > 0; {
		p, err := rd.History(ctx, store.HistoryRequest{ConversationID: id, Direction: "before", MessageID: before, Limit: 200})
		if err != nil {
			return false
		}
		if len(p.Items) == 0 {
			break
		}
		for i := len(p.Items) - 1; i >= 0; i-- {
			m, ok := p.Items[i].(*workspace.Message)
			if !ok {
				continue
			}
			scanned++
			before = m.ID
			q := reqs[m.RequestID]
			if q == nil || m.Item == nil {
				continue
			}
			delete(reqs, m.RequestID)
			native := m.Item.ID
			if m.Item.Approval != nil {
				native = m.Item.Approval.RequestID
			}
			if e := c.reqs[native]; e != nil && !e.closed {
				continue
			}
			// The run it was written on is either the item's turn or the
			// run of its own a request gets: both are named when it closes,
			// and the store applies the one it holds.
			run, alt := m.Item.TurnID, "request:"+native
			if run == "" {
				run, alt = alt, ""
			}
			c.reqs[native] = &reqEntry{open: store.RequestUpdate{RunNative: run, Native: native, Question: q.Question,
				Action: q.Action, Choices: q.Choices, ResponseMode: q.ResponseMode, ExpiresAt: q.ExpiresAt, State: "open"}, alt: alt}
		}
	}
	return true
}
