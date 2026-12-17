package store

import (
	"slices"
	"strings"
)

// A request the agent asks before its turn is known, or of a turn that
// has ended, is kept on a run made up for it alone. Nothing but the
// request ever ends such a run: the agent does not know it.
const madeUpRun = "request:"

// MadeUpRun is the native name of the run made up for a request.
func MadeUpRun(request string) string { return madeUpRun + request }

// IsMadeUpRun reports whether a run was made up for a request.
func IsMadeUpRun(native string) bool { return strings.HasPrefix(native, madeUpRun) }

// ownRun selects a run r the agent itself reported.
const ownRun = `substr(r.native, 1, 8) <> 'request:'`

// RunStands reports whether a stop for the run a person saw (named) still
// means what the agent does now: that run is the active one, or it was
// made up for a question that is open still, by its native name in open.
// The agent then waits on it whichever run is named as active. A run that
// came after it was never seen and is not stopped.
func RunStands(named, active string, open []string) bool {
	return named == active || IsMadeUpRun(named) && slices.Contains(open, strings.TrimPrefix(named, madeUpRun))
}

// showWaitingRun shows a run made up for a question still open where the
// conversation shows none: the agent waits, whatever its own runs say. It
// runs once every part of a reading is in, so it sees them all.
func (tx *wtx) showWaitingRun(conversation string) error {
	n, err := tx.exec(`UPDATE conversation SET active_run = COALESCE((SELECT r.id FROM run r WHERE r.conversation = conversation.id
		AND r.generation = conversation.generation AND r.ended_at = 0 AND NOT `+ownRun+`
		AND EXISTS (SELECT 1 FROM request q WHERE q.run = r.id AND q.state IN `+pendingRequest+`)
		ORDER BY r.started_at DESC, r.rowid DESC LIMIT 1), '') WHERE id = ? AND active_run = ''
		AND EXISTS (SELECT 1 FROM run r JOIN request q ON q.run = r.id WHERE r.conversation = conversation.id AND r.ended_at = 0
			AND r.generation = conversation.generation AND q.state IN `+pendingRequest+` AND NOT `+ownRun+`)`, conversation)
	if err != nil || n == 0 {
		return err
	}
	return tx.bumpConversation(conversation)
}

// endMadeUpRun ends the run made up for a request with the request, in
// the same transaction: a helper that stops right after the answer was
// recorded leaves no run waiting that nobody would end.
func (tx *wtx) endMadeUpRun(request string) error {
	var run, native, conversation string
	if err := tx.row(`SELECT r.id, r.native, r.conversation FROM request q JOIN run r ON r.id = q.run WHERE q.id = ?`, request).
		Scan(&run, &native, &conversation); err != nil {
		return err
	}
	if !IsMadeUpRun(native) {
		return nil
	}
	n, err := tx.exec(`UPDATE run SET phase = 'completed', ended_at = MAX(started_at, ?), rev = rev + 1 WHERE id = ? AND ended_at = 0
		AND NOT EXISTS (SELECT 1 FROM request q WHERE q.run = run.id AND q.state IN `+pendingRequest+`)`, tx.now(), run)
	if err != nil || n == 0 {
		return err
	}
	tx.touch(kindRun, run)
	// No request is open on it any more; a stop sent to it has nothing left
	// to stop, whether or not it was the run the conversation showed.
	if err := tx.settleStops(run, "completed"); err != nil {
		return err
	}
	n, err = tx.exec(`UPDATE conversation SET active_run = '' WHERE id = ? AND active_run = ?`, conversation, run)
	if err != nil {
		return err
	}
	if n > 0 {
		if err := tx.bumpConversation(conversation); err != nil {
			return err
		}
		if err := tx.showWaitingRun(conversation); err != nil {
			return err
		}
	}
	// What waited for the run or for its stop may go now.
	return tx.refreshHolds(conversation)
}
