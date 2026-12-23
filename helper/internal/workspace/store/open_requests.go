package store

import (
	"context"
	"encoding/json"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// OpenRequest is a request still waiting for an answer, with the source's
// own names for it and its run: what a reader that started again needs
// to bring it in line with what the agent waits on now.
type OpenRequest struct {
	Occurrence                        string
	ConversationID, ID, Generation    string
	RunNative, Native                 string
	Question, ResponseMode, ExpiresAt string
	Action                            workspace.Action
	Choices                           []workspace.Choice
	Form                              *workspace.Form
	// Unanswerable is why it could not be answered from here when read.
	Unanswerable string
	// Picks are the only choices its route took when read.
	Picks []string
	// Rev is the revision these are of: an answer names the one its
	// person saw.
	Rev int64
	// Linked is the approval the request's question stands for at the
	// terminal, as its message names it: the same prompt, not another.
	Linked string
	// AskedAt is when the agent asked it, as the item of its message says;
	// "" when no message names it.
	AskedAt string
}

// OpenRequests returns every request still waiting for an answer in the
// conversations a session serves, however long their history. It only
// reads.
func (s *Store) OpenRequests(ctx context.Context, session string) ([]OpenRequest, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT q.conversation, q.id, q.generation, r.native, q.native, q.question,
		q.mode, q.expires, q.action, q.choices, q.form, q.occurrence, q.unanswerable, q.picks, q.rev,
		COALESCE((SELECT json_extract(m.item, '$.question.requestId') FROM message m WHERE m.conversation = q.conversation AND m.request = q.id
			AND m.item <> '' LIMIT 1), ''),
		COALESCE((SELECT json_extract(m.item, '$.at') FROM message m WHERE m.conversation = q.conversation AND m.request = q.id
			AND m.item <> '' LIMIT 1), '') FROM request q JOIN run r ON r.id = q.run
		JOIN conversation c ON c.id = q.conversation
		WHERE c.session = ? AND c.superseded_by = '' AND q.state IN `+pendingRequest+` ORDER BY q.rowid`, session)
	if err != nil {
		return nil, unavailable("open requests", err)
	}
	defer rows.Close()
	var out []OpenRequest
	for rows.Next() {
		var o OpenRequest
		var action, choices, form, picks string
		if err := rows.Scan(&o.ConversationID, &o.ID, &o.Generation, &o.RunNative, &o.Native, &o.Question,
			&o.ResponseMode, &o.ExpiresAt, &action, &choices, &form, &o.Occurrence, &o.Unanswerable, &picks, &o.Rev, &o.Linked, &o.AskedAt); err != nil {
			return nil, unavailable("open requests", err)
		}
		if err := json.Unmarshal([]byte(action), &o.Action); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(choices), &o.Choices); err != nil {
			return nil, err
		}
		o.Picks = decodePicks(picks)
		if form != "" {
			o.Form = &workspace.Form{}
			if err := json.Unmarshal([]byte(form), o.Form); err != nil {
				return nil, err
			}
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, unavailable("open requests", err)
	}
	return out, nil
}
