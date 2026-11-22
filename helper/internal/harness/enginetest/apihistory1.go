package enginetest

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"

	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

// The messages route of OpenCode 1.x and Kilo Code, GET /session/{id}/message:
// a list of {info, parts}, the message as the stream's message.updated gave
// it with its parts as the newest message.part.updated of each left them.
// With `limit` the answer is the newest messages, oldest first (recorded
// from OpenCode 1.18.35 with ?limit=2 and Kilo Code 7.8.27). The route is
// built from the journal, as the real server answers from its own store.
func (s *APIServer) messages1(sess string, q url.Values) (int, []byte) {
	type message struct {
		info  json.RawMessage
		parts []string
		last  map[string]json.RawMessage
	}
	asked := s.waitHistory()
	var order []string
	byID := map[string]*message{}
	lines, read := s.read(0)
	s.readHistory(asked, read)
	for _, l := range lines {
		typ, props, err := sessiongen.OpenCodeEvent(l)
		if err != nil {
			continue
		}
		var p struct {
			SessionID string          `json:"sessionID"`
			Info      json.RawMessage `json:"info"`
			Part      json.RawMessage `json:"part"`
		}
		if json.Unmarshal(props, &p) != nil {
			continue
		}
		switch typ {
		case "message.updated":
			var in struct {
				ID        string `json:"id"`
				SessionID string `json:"sessionID"`
			}
			if json.Unmarshal(p.Info, &in) != nil || in.SessionID != sess || in.ID == "" {
				continue
			}
			m := byID[in.ID]
			if m == nil {
				m = &message{last: map[string]json.RawMessage{}}
				byID[in.ID] = m
				order = append(order, in.ID)
			}
			m.info = p.Info
		case "message.part.updated":
			var pt struct {
				ID        string `json:"id"`
				MessageID string `json:"messageID"`
				SessionID string `json:"sessionID"`
			}
			if json.Unmarshal(p.Part, &pt) != nil || pt.SessionID != sess || pt.ID == "" {
				continue
			}
			m := byID[pt.MessageID]
			if m == nil {
				continue
			}
			if _, ok := m.last[pt.ID]; !ok {
				m.parts = append(m.parts, pt.ID)
			}
			m.last[pt.ID] = p.Part
		}
	}
	if q.Get("limit") != "" {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil || n <= 0 {
			return http.StatusBadRequest, nil
		}
		order = order[max(len(order)-n, 0):]
	}
	out := make([]map[string]any, 0, len(order))
	for _, id := range order {
		m := byID[id]
		parts := make([]json.RawMessage, 0, len(m.parts))
		for _, pid := range m.parts {
			parts = append(parts, m.last[pid])
		}
		out = append(out, map[string]any{"info": m.info, "parts": parts})
	}
	return http.StatusOK, jsonOf(out)
}
