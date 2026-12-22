package store

import (
	"database/sql"
	"strings"
	"unicode"
	"unicode/utf8"
)

// When an older store first learns a name, publish it on every conversation
// of the project. A partial reading must never clear or reassign a label.
func (tx *wtx) rememberProject(id, name string) error {
	if id == "" || name == "" {
		return nil
	}
	if !utf8.ValidString(name) || name == "." || name == ".." ||
		strings.ContainsAny(name, "/\\") || strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control) }) >= 0 {
		return nil
	}
	// Validate the whole label first, then keep the same UTF-8 prefix on
	// the session and conversation, even on a multibyte boundary.
	name = name[:chunkEnd(name, 255)]
	if strings.TrimSpace(name) == "" {
		return nil
	}
	n, err := tx.exec(`INSERT INTO project_name(project,name) VALUES(?,?) ON CONFLICT(project) DO NOTHING`, id, name)
	if err != nil || n == 0 {
		return err
	}
	ids, err := tx.strings(`UPDATE conversation SET rev=rev+1 WHERE project=? RETURNING id`, id)
	if err != nil {
		return err
	}
	if len(ids) > 0 {
		tx.projectsChanged = true
	}
	for _, conversation := range ids {
		tx.touch(kindConversation, conversation)
	}
	return nil
}

// upsertConversation creates a conversation the first time it is named.
// A new generation means a new agent process: nothing queued for the old
// one may reach it, a claim on the old one may have been typed, and
// requests of the old one can no longer be answered.
func (tx *wtx) upsertConversation(r Reading, u ConversationUpdate) error {
	id := r.ConversationID
	if err := tx.rememberProject(u.ProjectID, u.ProjectName); err != nil {
		return err
	}
	status, err := encodeJSON(u.Status)
	if err != nil {
		return err
	}
	offered := ""
	if u.Actions != nil {
		if offered, err = encodeJSON(u.Actions); err != nil {
			return err
		}
	}
	var generation, session, title, titleFrom, subject string
	var first bool
	err = tx.row(`SELECT generation, session, title, title_source, subject, subject_first FROM conversation WHERE id = ?`, id).
		Scan(&generation, &session, &title, &titleFrom, &subject, &first)
	next, nextFirst := u.subject()
	if err == sql.ErrNoRows {
		if u.ProjectID == "" || u.Agent == "" || u.Generation == "" || u.Availability == "" || (u.Route != "terminal" && u.Route != "direct") {
			return invalid("a new conversation needs project, agent, route, generation and availability")
		}
		if u.Title == "" {
			u.TitleFrom = ""
		}
		u.Title, u.TitleFrom = withSubject(u.Title, u.TitleFrom, next)
		if err := tx.giveMark(u.ProjectID); err != nil {
			return err
		}
		if _, err := tx.exec(`INSERT INTO conversation(id, project, title, title_source, subject, subject_first, agent, route, generation, availability, session,
			status, offered, history, history_reason, updated_at, rev) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,1)`, id, u.ProjectID,
			u.Title, u.TitleFrom, next, nextFirst, u.Agent, u.Route, u.Generation, u.Availability, u.SessionID, status, offered, u.History, u.HistoryReason,
			tx.now()); err != nil {
			return err
		}
		if _, err := tx.exec(`INSERT INTO draft(conversation, text, rev) VALUES(?, '', 1)`, id); err != nil {
			return err
		}
		tx.touch(kindConversation, id)
		tx.touch(kindDraft, id)
		return nil
	}
	if err != nil {
		return err
	}
	if u.Availability != "" && u.Availability != "online" && u.SessionID != "" && session != "" && u.SessionID != session {
		// A late word of a session the conversation left: it is shown in
		// another one now, which alone says whether it is online.
		u.Availability, u.SessionID = "", ""
	}
	// cleared is the generation whose change clears the active run: none
	// when the process that ran it is only named now.
	cleared := u.Generation
	switch {
	case u.Generation == "" || u.Generation == generation:
	case u.Adopts != "" && u.Adopts == generation:
		if err := tx.adoptGeneration(id, generation, u.Generation); err != nil {
			return err
		}
		cleared = ""
	default:
		if err := tx.endGeneration(r, generation); err != nil {
			return err
		}
	}
	if next != "" && (subject == "" || (!first && nextFirst)) {
		subject, first = next, nextFirst
	}
	// The subject is kept for the title of its kind; no client reads it, so
	// it changes no revision.
	if _, err := tx.exec(`UPDATE conversation SET subject = ?, subject_first = ? WHERE id = ?`, subject, first, id); err != nil {
		return err
	}
	title, titleFrom = settledTitle(title, titleFrom, subject, u)
	n, err := tx.exec(`UPDATE conversation SET
		title = CASE WHEN ? <> '' THEN ? ELSE title END,
		title_source = CASE WHEN ? <> '' THEN ? ELSE title_source END,
		generation = CASE WHEN ? <> '' THEN ? ELSE generation END,
		availability = CASE WHEN ? <> '' THEN ? ELSE availability END,
		session = CASE WHEN ? <> '' THEN ? ELSE session END,
		status = CASE WHEN ? <> '' THEN ? ELSE status END,
		offered = CASE WHEN ? <> '' THEN ? WHEN ? <> '' AND ? <> generation THEN '' ELSE offered END,
		active_run = CASE WHEN ? <> '' AND ? <> generation THEN '' ELSE active_run END,
		history_reason = CASE WHEN ? <> '' THEN ? ELSE history_reason END,
		history = CASE WHEN ? <> '' THEN ? ELSE history END,
		rev = rev + 1
		WHERE id = ? AND (? NOT IN ('', title) OR (? <> '' AND ? <> title_source) OR ? NOT IN ('', generation) OR ? NOT IN ('', availability)
			OR ? NOT IN ('', session) OR ? NOT IN ('', status) OR ? NOT IN ('', offered)
			OR ? NOT IN ('', history) OR (? <> '' AND ? <> history_reason))`,
		title, title, title, titleFrom, u.Generation, u.Generation, u.Availability, u.Availability, u.SessionID, u.SessionID,
		status, status, offered, offered, u.Generation, u.Generation, cleared, cleared,
		u.History, u.HistoryReason, u.History, u.History,
		id, title, title, titleFrom, u.Generation, u.Availability, u.SessionID, status, offered, u.History, u.History, u.HistoryReason)
	if n > 0 {
		tx.touch(kindConversation, id)
	}
	return err
}

// titleRank orders where a title comes from: a name a person gave, the
// agent's own title, a prompt's subject, the session's default name.
func titleRank(from string) int {
	switch from {
	case TitleGiven:
		return 3
	case TitleAgent:
		return 2
	case TitlePrompt:
		return 1
	}
	return 0
}

// nextTitle is the title and its source an update leaves on a stored
// conversation, "" to keep the stored one. A title of a lower kind never
// replaces one of a higher, unless the agent took back its own title
// (dropped); a name and an agent's title follow their source; a prompt's
// subject, once there, is kept.
func nextTitle(title, from, next, nextFrom string, dropped bool) (string, string) {
	switch r, n := titleRank(from), titleRank(nextFrom); {
	case next == "":
		return "", ""
	case dropped && from == TitleAgent && n < r:
		return next, nextFrom
	case n < r:
		return "", ""
	case n == r && nextFrom == TitlePrompt && title != "":
		return "", ""
	}
	return next, nextFrom
}

// settledTitle is the title and its source an update leaves on a stored
// conversation, "" to keep the stored one. The subject of the first prompt,
// once known, is the title of its kind: a later prompt's subject, read from
// the end of a long history, never stands in for it.
func settledTitle(title, from, subject string, u ConversationUpdate) (string, string) {
	next, nextFrom := u.Title, u.TitleFrom
	if subject != "" && titleRank(nextFrom) <= titleRank(TitlePrompt) {
		next, nextFrom = subject, TitlePrompt
	}
	t, f := nextTitle(title, from, next, nextFrom, u.TitleDropped)
	if t == "" {
		t, f = title, from
	}
	if t, f = withSubject(t, f, subject); t == title && f == from {
		return "", ""
	}
	return t, f
}

// withSubject is a title of the prompt's kind or lower given as the first
// prompt's subject, where that is known.
func withSubject(title, from, subject string) (string, string) {
	if subject != "" && titleRank(from) <= titleRank(TitlePrompt) {
		return subject, TitlePrompt
	}
	return title, from
}

func (tx *wtx) endGeneration(r Reading, old string) error {
	conversation := r.ConversationID
	if err := tx.retireGeneration(conversation, old); err != nil {
		return err
	}
	runs, err := tx.strings(`SELECT id FROM run WHERE conversation = ? AND generation = ? AND ended_at = 0`, conversation, old)
	if err != nil {
		return err
	}
	for _, run := range runs {
		if _, err := tx.exec(`UPDATE run SET ended_at = ?, rev = rev + 1 WHERE id = ?`, tx.now(), run); err != nil {
			return err
		}
		tx.touch(kindRun, run)
		if err := tx.runEnded(r, old, run); err != nil {
			return err
		}
	}
	ids, err := tx.strings(`SELECT id FROM request WHERE conversation = ? AND generation = ? AND state IN `+pendingRequest, conversation, old)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := tx.closeRequest(r, old, id, RequestUpdate{State: "cancelled"}); err != nil {
			return err
		}
	}
	return nil
}

// adoptGeneration moves what a process recorded before it was identified
// (ConversationUpdate.Adopts) to the generation that names it: the same
// process goes on, so its runs and requests keep their ids and stay as
// they are. What was asked of it while it was not known was never sent
// and is withdrawn, as for any generation left.
func (tx *wtx) adoptGeneration(conversation, old, generation string) error {
	if err := tx.retireGeneration(conversation, old); err != nil {
		return err
	}
	for _, t := range []struct{ table, kind string }{{"run", kindRun}, {"request", kindRequest}} {
		ids, err := tx.strings(`UPDATE `+t.table+` SET generation = ?, rev = rev + 1 WHERE conversation = ? AND generation = ? RETURNING id`,
			generation, conversation, old)
		if err != nil {
			return err
		}
		for _, id := range ids {
			tx.touch(t.kind, id)
		}
	}
	_, err := tx.exec(`UPDATE source SET generation = ? WHERE conversation = ? AND generation = ?`, generation, conversation, old)
	return err
}

// retireGeneration remembers that a generation is over, so its process
// cannot take the conversation back later, and settles what was asked of
// it: queued effects are withdrawn, claimed ones may have been typed.
func (tx *wtx) retireGeneration(conversation, old string) error {
	if err := tx.clearChanges(conversation); err != nil {
		return err
	}
	if _, err := tx.exec(`INSERT OR IGNORE INTO generation_end(conversation, generation) VALUES(?, ?)`, conversation, old); err != nil {
		return err
	}
	queued, err := tx.effectIDs(`conversation = ? AND generation = ? AND state = 'queued'`, conversation, old)
	if err != nil {
		return err
	}
	for _, id := range queued {
		if err := tx.withdrawEffect(id, reasonGeneration); err != nil {
			return err
		}
	}
	claimed, err := tx.effectIDs(`conversation = ? AND generation = ? AND state = 'claimed'`, conversation, old)
	if err != nil {
		return err
	}
	for _, id := range claimed {
		if err := tx.markUncertain(id, reasonDeliveryUnknown); err != nil {
			return err
		}
	}
	return nil
}

// runID finds a run by the agent's own ID within one generation: a new
// agent process may number its runs from the start again.
func (tx *wtx) runID(conversation, generation, native string) (string, error) {
	var id string
	err := tx.row(`SELECT id FROM run WHERE conversation = ? AND generation = ? AND native = ?`, conversation, generation, native).Scan(&id)
	return id, notFound(err)
}

// upsertRun records a run of the current generation. A run with no end is
// the conversation's active run. A run that has ended stays ended, so a
// late report of it running changes nothing. It reports whether the run
// ended now, so the reading can clean up after it once its own closures
// and proof are in.
func (tx *wtx) upsertRun(r Reading, generation string, u RunUpdate) (string, bool, error) {
	conversation := r.ConversationID
	var ended int64
	if !u.EndedAt.IsZero() {
		ended = u.EndedAt.UnixMilli()
	}
	id, err := tx.runID(conversation, generation, u.Native)
	changed := true
	switch {
	case err == ErrNotFound:
		id = tx.s.opts.NewID()
		var session string
		var start int
		if session, start, err = tx.ownerOf("run", conversation, u.Native, "", u.Session, u.Start); err != nil {
			return "", false, err
		}
		_, err = tx.exec(`INSERT INTO run(id, conversation, native, generation, phase, reason, started_at, ended_at, session, start, rev)
			VALUES(?,?,?,?,?,?,?,?,?,?,1)`, id, conversation, u.Native, generation, u.Phase, u.Reason, u.StartedAt.UnixMilli(), ended,
			session, start)
	case err == nil:
		var was int64
		var phase, reason string
		if err := tx.row(`SELECT ended_at, phase, reason FROM run WHERE id = ?`, id).Scan(&was, &phase, &reason); err != nil {
			return "", false, err
		}
		if was != 0 {
			return id, false, nil
		}
		// A restart replays live turns. Preserve the revision on a replay
		// but still restore the pointer to the active run below.
		changed = ended != 0 || phase != u.Phase || reason != u.Reason
		if changed {
			_, err = tx.exec(`UPDATE run SET phase = ?, reason = ?, ended_at = ?, rev = rev + 1 WHERE id = ?`, u.Phase, u.Reason, ended, id)
		}
	}
	if err != nil {
		return "", false, err
	}
	if changed {
		tx.touch(kindRun, id)
	}
	var n int64
	switch {
	case ended != 0:
		n, err = tx.exec(`UPDATE conversation SET active_run = '' WHERE id = ? AND active_run = ?`, conversation, id)
	case IsMadeUpRun(u.Native):
		// The agent's own run stays the one shown and stopped while it runs;
		// one made up for a request stands in only where there is none.
		n, err = tx.exec(`UPDATE conversation SET active_run = ? WHERE id = ? AND active_run <> ? AND NOT EXISTS (SELECT 1 FROM run r
			WHERE r.id = conversation.active_run AND r.ended_at = 0 AND r.generation = ? AND `+ownRun+`)`, id, conversation, id, generation)
	default:
		n, err = tx.exec(`UPDATE conversation SET active_run = ? WHERE id = ? AND active_run <> ?`, id, conversation, id)
	}
	if err != nil {
		return "", false, err
	}
	if n > 0 {
		if err := tx.bumpConversation(conversation); err != nil {
			return "", false, err
		}
	}
	return id, ended != 0, nil
}

// carryTitle leaves the winner of a merge the title of the two. The live
// conversation's, the one the reading named, is the newer word of its
// kind whichever wins by age, and the agent taking its title back in that
// reading (dropped) clears the other's agent title too. Of two prompts'
// subjects, one read from the start goes before one read from a tail,
// else the older conversation's, the winner's.
func (tx *wtx) carryTitle(winner, loser, live string, dropped bool) error {
	var wt, wf, ws, lt, lf, ls string
	var wFirst, lFirst bool
	if err := tx.row(`SELECT title, title_source, subject, subject_first FROM conversation WHERE id = ?`, winner).Scan(&wt, &wf, &ws, &wFirst); err != nil {
		return err
	}
	if err := tx.row(`SELECT title, title_source, subject, subject_first FROM conversation WHERE id = ?`, loser).Scan(&lt, &lf, &ls, &lFirst); err != nil {
		return err
	}
	old, oldFrom, now, nowFrom := wt, wf, lt, lf
	if live == winner {
		old, oldFrom, now, nowFrom = lt, lf, wt, wf
	}
	title, from := old, oldFrom
	if t, f := nextTitle(old, oldFrom, now, nowFrom, dropped); t != "" {
		title, from = t, f
	}
	if oldFrom == TitlePrompt && nowFrom == TitlePrompt {
		title, from = wt, wf
	}
	// A first prompt's subject before one read from a tail, else the older
	// conversation's.
	subject, first := ws, wFirst
	if ws == "" || (lFirst && !wFirst) {
		subject, first = ls, lFirst
	}
	title, from = withSubject(title, from, subject)
	_, err := tx.exec(`UPDATE conversation SET title = ?, title_source = ?, subject = ?, subject_first = ? WHERE id = ?`,
		title, from, subject, first, winner)
	return err
}

// subject is the prompt's subject an update brings, and whether it is the
// first prompt's, read from the start of the history. A prompt's title
// is such a subject when none is named.
func (u ConversationUpdate) subject() (string, bool) {
	if u.Subject == "" && u.TitleFrom == TitlePrompt {
		return u.Title, false
	}
	return u.Subject, u.Subject != "" && u.SubjectFirst
}
