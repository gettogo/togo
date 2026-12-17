package store

import "strings"

// A request the agent asks before its turn is known, or of a turn that
// has ended, is kept on a run made up for it alone. Nothing but the
// request ever ends such a run: the agent does not know it.
const madeUpRun = "request:"

// MadeUpRun is the native name of the run made up for a request.
func MadeUpRun(request string) string { return madeUpRun + request }

// IsMadeUpRun reports whether a run was made up for a request.
func IsMadeUpRun(native string) bool { return strings.HasPrefix(native, madeUpRun) }

// endMadeUpRun ends the run made up for a request with the request, in
// the same transaction: a helper that stops right after the answer was
// recorded leaves no run waiting that nobody would end. The conversation
// goes back to the agent's own run, if one is under way.
func (tx *wtx) endMadeUpRun(request string) error {
	var run, native, conversation, generation string
	if err := tx.row(`SELECT r.id, r.native, r.conversation, r.generation FROM request q JOIN run r ON r.id = q.run WHERE q.id = ?`, request).
		Scan(&run, &native, &conversation, &generation); err != nil {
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
	n, err = tx.exec(`UPDATE conversation SET active_run = COALESCE((SELECT id FROM run WHERE conversation = ? AND generation = ? AND ended_at = 0
		ORDER BY started_at DESC, rowid DESC LIMIT 1), '') WHERE id = ? AND active_run = ?`, conversation, generation, conversation, run)
	if err != nil {
		return err
	}
	if n > 0 {
		if err := tx.bumpConversation(conversation); err != nil {
			return err
		}
	}
	// What waited for the run or for its stop may go now.
	return tx.refreshHolds(conversation)
}
