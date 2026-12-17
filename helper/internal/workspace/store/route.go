package store

import "database/sql"

// route decides which conversation a reading belongs to. A conversation
// that was merged sends it to the one it was merged into, where its source
// now is. An agent process whose generation of the conversation is known
// to be over, which reports again (it was only showing another
// conversation, or an event was missed), is a live agent all the same: it
// gets a conversation of its own, and its later readings follow its feed
// there. It never takes the conversation back or closes anything of the
// agent serving it now.
func (tx *wtx) route(r *Reading) error {
	named := r.ConversationID
	id, err := tx.current(named)
	if err == ErrNotFound {
		return nil
	}
	if err != nil {
		return err
	}
	if r.Feed != "" {
		var split string
		err := tx.row(`SELECT s.conversation FROM source s JOIN split p ON p.target = s.conversation
			WHERE p.conversation IN (?, ?) AND s.feed = ?`, named, id, r.Feed).Scan(&split)
		if err == nil {
			r.ConversationID = split
			return nil
		}
		if err != sql.ErrNoRows {
			return err
		}
	}
	r.ConversationID = id
	// The reading's agent process: the generation it states, or else the
	// one its feed was read under. A status and a transcript come in
	// separate readings, in either order, and both must find the agent.
	generation := ""
	if r.Conversation != nil {
		generation = r.Conversation.Generation
	}
	if generation == "" && r.Feed != "" {
		err := tx.row(`SELECT generation FROM source WHERE conversation IN (?, ?) AND feed = ?`, named, id, r.Feed).Scan(&generation)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
	}
	if generation == "" {
		return nil
	}
	var current string
	var ended bool
	if err := tx.row(`SELECT generation, EXISTS(SELECT 1 FROM generation_end WHERE conversation IN (?, ?) AND generation = ?)
		FROM conversation WHERE id = ?`, named, id, generation, id).Scan(&current, &ended); err != nil {
		return err
	}
	if !ended || current == generation {
		return nil
	}
	target, err := tx.splitFor(id, generation)
	if err != nil {
		return err
	}
	// Every source the agent was read from goes with it, so a later
	// reading of any of them follows it, whatever it carries.
	if _, err := tx.exec(`UPDATE OR IGNORE source SET conversation = ? WHERE conversation IN (?, ?) AND generation = ?`,
		target, named, id, generation); err != nil {
		return err
	}
	r.ConversationID = target
	return nil
}

// splitFor returns the conversation given to an ended generation that
// reported again, making it the first time: the same project, agent and
// name, with nothing of the conversation it came from.
func (tx *wtx) splitFor(id, generation string) (string, error) {
	var target string
	err := tx.row(`SELECT target FROM split WHERE conversation = ? AND generation = ?`, id, generation).Scan(&target)
	if err == nil || err != sql.ErrNoRows {
		return target, err
	}
	target = tx.s.opts.NewID()
	if _, err := tx.exec(`INSERT INTO conversation(id, project, title, title_source, subject, subject_first, agent, route, generation, availability, session,
		native, updated_at, rev) SELECT ?, project, title, title_source, subject, subject_first, agent, route, ?, 'unknown', session, native, ?, 1
		FROM conversation WHERE id = ?`, target, generation, tx.now(), id); err != nil {
		return "", err
	}
	if _, err := tx.exec(`INSERT INTO draft(conversation, text, rev) VALUES(?, '', 1)`, target); err != nil {
		return "", err
	}
	if _, err := tx.exec(`INSERT INTO split(conversation, generation, target) VALUES(?, ?, ?)`, id, generation, target); err != nil {
		return "", err
	}
	tx.touch(kindConversation, target)
	tx.touch(kindDraft, target)
	return target, nil
}
