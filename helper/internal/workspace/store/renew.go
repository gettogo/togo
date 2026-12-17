package store

import (
	"database/sql"
	"slices"
	"time"
)

// A restarted agent may ask again under the very same ID. Check its item
// before the request updates. A single reading can already contain the
// closure of this new ask, which proves nothing about the earlier answer.
func (tx *wtx) askedAgain(r Reading, generation string, m SourceMessage) error {
	if m.RequestNative == "" || m.RunNative == "" || m.Item == nil || m.Item.At.IsZero() ||
		m.Item.Question != nil && m.Item.Question.UnrecordedTime {
		return nil
	}
	var request, at, state string
	var ended int64
	err := tx.row(`SELECT q.id, COALESCE(json_extract(m.item, '$.at'), ''), q.state, u.ended_at
		FROM message m JOIN request q ON q.id=m.request JOIN run u ON u.id=q.run
		WHERE m.conversation=? AND m.source_key=? AND m.item<>'' AND q.generation=? AND q.native=? AND u.native=?`,
		r.ConversationID, m.Key, generation, m.RequestNative, m.RunNative).Scan(&request, &at, &state, &ended)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	was, err := time.Parse(time.RFC3339Nano, at)
	if err != nil || !m.Item.At.After(was) {
		return nil
	}
	if state != "open" && state != "claimed" && state != stateUncertain {
		// A later transcript item alone cannot reopen a closed request.
		if ended != 0 || !slices.ContainsFunc(r.Requests, func(u RequestUpdate) bool {
			return u.RunNative == m.RunNative && u.Native == m.RequestNative && u.State == "open"
		}) {
			return nil
		}
		if _, err := tx.exec(`UPDATE effect SET stale=1 WHERE kind='answer' AND request=? AND state='settled'`, request); err != nil {
			return err
		}
		if _, err := tx.exec(`UPDATE request SET state='open', command='', decision='', choice='' WHERE id=?`, request); err != nil {
			return err
		}
	}
	if _, err := tx.exec(`UPDATE request SET rev=rev+1 WHERE id=?`, request); err != nil {
		return err
	}
	return tx.requestRenewed(request)
}
