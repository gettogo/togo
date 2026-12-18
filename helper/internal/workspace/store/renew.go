package store

import (
	"database/sql"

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
	var request, at string
	err := tx.row(`SELECT q.id, COALESCE(json_extract(m.item, '$.at'), '')
		FROM message m JOIN request q ON q.id=m.request JOIN run u ON u.id=q.run
		WHERE m.conversation=? AND m.source_key=? AND m.item<>'' AND q.generation=? AND q.native=? AND u.native=?
			AND q.occurrence='' AND q.state IN `+pendingRequest,
		r.ConversationID, m.Key, generation, m.RequestNative, m.RunNative).Scan(&request, &at)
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
	if _, err := tx.exec(`UPDATE request SET rev=rev+1 WHERE id=?`, request); err != nil {
		return err
	}
	return tx.requestRenewed(request)
}

// Only a distinct live call can reuse a closed request number. Retire the
// prior occurrence so a delayed open or closure cannot displace this one.
func (tx *wtx) newOccurrence(id, prior string, u RequestUpdate, action, choices, form string) error {
	var past bool
	if err := tx.row(`SELECT EXISTS(SELECT 1 FROM past_ask WHERE request=? AND occurrence=?)`, id, u.Occurrence).Scan(&past); err != nil || past {
		return err
	}
	if prior != "" {
		if _, err := tx.exec(`INSERT INTO past_ask VALUES(?,?)`, id, prior); err != nil {
			return err
		}
	}
	if _, err := tx.exec(`UPDATE effect SET stale=1 WHERE kind='answer' AND request=? AND state='settled'`, id); err != nil {
		return err
	}
	// A new occurrence is a new ask: it belongs to the start that asks it.
	if _, err := tx.exec(`UPDATE request SET occurrence=?,decision='',choice='',start=?,
		session=COALESCE(NULLIF(?, ''), (SELECT c.session FROM conversation c WHERE c.id = request.conversation), ''),
		state=CASE WHEN state IN `+pendingRequest+` THEN state ELSE 'open' END,
		command=CASE WHEN state IN `+pendingRequest+` THEN command ELSE '' END WHERE id=?`, u.Occurrence, u.Start, u.Session, id); err != nil {
		return err
	}
	return tx.changeRequest(id, u, action, choices, form)
}
