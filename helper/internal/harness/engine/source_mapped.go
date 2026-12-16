package engine

import (
	"encoding/json"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/harness/source/rpc"
)

// mappedSource follows only records that reached the mapper. A held SSE
// event, a child thread or the tailer's pending bytes must not advance it.
type mappedSource struct {
	path   string
	file   harness.FileRead
	conv   string
	cursor source.Cursor
}

func (s *sess) mappedLocked(rec harness.Record) {
	run := s.feeds[rec.Source]
	if run == nil || s.ad == nil {
		return
	}
	agent := s.ad.Adapter.Adapter
	if (agent == "pi" && rec.Source == "session") || (agent == "claude" && rec.Source == "transcript") {
		run.mapped = mappedSource{path: rec.File, file: rec.FileRead}
		return
	}
	if rec.Data == nil {
		return
	}
	var c source.Cursor
	switch {
	case agent == "crush" && rec.Source == "chat":
		var row struct{ ID string }
		if json.Unmarshal(rec.Data, &row) == nil {
			c.Native = row.ID
		}
	case agent == "codex" && rec.Source == "appserver":
		c = rpc.MappedTurn(rec.Data, s.conv)
	case (agent == "opencode" || agent == "opencode2") && rec.Source == "events":
		c.Native = mappedMessage(rec.Data, s.conv)
	}
	if c.Native != "" {
		run.mapped = mappedSource{cursor: c, conv: s.conv}
	}
}

func mappedMessage(raw []byte, conv string) string {
	type info struct{ ID, SessionID string }
	var event struct {
		Type, Conversation string
		Properties         struct{ Info info }
		Data               struct {
			ID, SessionID, InboxID, AssistantMessageID string
			Info                                       info
		}
	}
	if json.Unmarshal(raw, &event) != nil {
		return ""
	}
	switch event.Type {
	case "session.message":
		if event.Conversation == conv {
			if event.Data.Info.SessionID == conv {
				return event.Data.Info.ID
			}
			return event.Data.ID
		}
	case "message.updated":
		if event.Properties.Info.SessionID == conv {
			return event.Properties.Info.ID
		}
	case "session.inbox.enqueued":
		if event.Data.SessionID == conv {
			return event.Data.InboxID
		}
	default:
		if event.Data.SessionID == conv {
			return event.Data.AssistantMessageID
		}
	}
	return ""
}
