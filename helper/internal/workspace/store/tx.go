package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
)

// Record kinds, as they appear in events and snapshots.
const (
	kindConversation = "conversation"
	kindDraft        = "draft"
	kindMessage      = "message"
	kindRun          = "run"
	kindChange       = "change"
	kindRequest      = "request"
	kindReceipt      = "receipt"
)

// ref names one record that a transaction changed.
type ref struct{ Kind, ID string }

// wtx is one write transaction. It remembers which records changed so the
// commit can carry exactly one event batch that names them.
type wtx struct {
	*sql.Tx
	ctx     context.Context
	s       *Store
	changed []ref
	removed map[ref]string
	seen    map[ref]bool
	bumped  map[string]bool
	serial  int64
	flush   bool
	// A changed label or mark also wakes the session roster after commit.
	projectsChanged bool
	// movedTo sends what a reading says about a request in the run it has
	// just moved from to the run it moved to, keyed by run and native id.
	movedTo map[string]string
	// ending lists runs whose still open requests this reading will cancel
	// after recording explicit outcomes.
	ending []string
}

// bumpConversation gives a conversation a new revision once per
// transaction. Its actions and active run are derived from its requests
// and runs, so any change to those is a change to the conversation too.
func (tx *wtx) bumpConversation(id string) error {
	if tx.bumped[id] {
		return nil
	}
	tx.bumped[id] = true
	if _, err := tx.exec(`UPDATE conversation SET rev = rev + 1 WHERE id = ?`, id); err != nil {
		return err
	}
	tx.touch(kindConversation, id)
	return nil
}

func (tx *wtx) touch(kind, id string) {
	r := ref{kind, id}
	if !tx.seen[r] {
		tx.seen[r] = true
		tx.changed = append(tx.changed, r)
	}
}

func (tx *wtx) exec(query string, args ...any) (int64, error) {
	res, err := tx.ExecContext(tx.ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (tx *wtx) row(query string, args ...any) *sql.Row {
	return tx.QueryRowContext(tx.ctx, query, args...)
}

func (tx *wtx) setMeta(name, value string) error {
	_, err := tx.exec(`INSERT INTO meta(name, value) VALUES(?, ?)
		ON CONFLICT(name) DO UPDATE SET value = excluded.value`, name, value)
	return err
}

func (tx *wtx) now() int64 { return tx.s.opts.Now().UnixMilli() }

// write runs fn in one immediate transaction on the single writing
// connection. When fn changed records, the event batch is written in the
// same transaction, and followers are woken only after the commit, so
// nothing is announced that did not happen. When the transaction needs it,
// the commit's serial is then recorded beside the file; if that fails the
// error is returned although the commit stands.
func (s *Store) write(ctx context.Context, fn func(tx *wtx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sqlTx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return unavailable("begin", err)
	}
	tx := &wtx{Tx: sqlTx, ctx: ctx, s: s, seen: map[ref]bool{}, bumped: map[string]bool{}}
	if err := fn(tx); err != nil {
		sqlTx.Rollback()
		if bad := secondOnline(err); bad != nil {
			return bad
		}
		return unavailable("write", err)
	}
	if len(tx.changed) > 0 {
		if err := s.appendEvent(tx); err != nil {
			sqlTx.Rollback()
			return unavailable("event", err)
		}
	}
	// Every commit moves the serial, whether or not it announces anything:
	// a claim changes no record a client sees, but a file that lost it has
	// gone back in time.
	if err := tx.row(`INSERT INTO meta(name, value) VALUES('serial', '1') ON CONFLICT(name)
		DO UPDATE SET value = CAST(value AS INTEGER) + 1 RETURNING CAST(value AS INTEGER)`).Scan(&tx.serial); err != nil {
		sqlTx.Rollback()
		return unavailable("serial", err)
	}
	step("commit")
	if err := sqlTx.Commit(); err != nil {
		sqlTx.Rollback()
		return unavailable("commit", err)
	}
	step("committed")
	if tx.projectsChanged {
		select {
		case s.projects <- struct{}{}:
		default:
		}
	}
	if len(tx.changed) > 0 {
		s.wake()
	}
	// Only a flushed record carries a guarantee the caller acts on; an
	// ordinary commit stands even if its record could not be written, and
	// the record is marked behind until a write succeeds.
	if err := s.writeRecord(tx.serial, tx.flush); err != nil && tx.flush {
		return err
	}
	return nil
}

// appendEvent numbers batches without gaps and stores the names of the
// records they changed, not copies. Follow reads the current state of every
// record named after a cursor in one transaction, so what a follower gets
// is always a consistent state. Old batches go once they are past the age
// or count limit.
func (s *Store) appendEvent(tx *wtx) error {
	var head int64
	if err := tx.row(`SELECT CAST(value AS INTEGER) FROM meta WHERE name = 'head'`).Scan(&head); err != nil && err != sql.ErrNoRows {
		return err
	}
	head++
	// Existing two-field references still decode. A third field
	// records a removal at the revision after the row's last update.
	refs := make([][]string, len(tx.changed))
	for i, r := range tx.changed {
		refs[i] = []string{r.Kind, r.ID}
		if deleted := tx.removed[r]; deleted != "" {
			refs[i] = append(refs[i], deleted)
		}
	}
	b, err := json.Marshal(refs)
	if err != nil {
		return err
	}
	now := tx.now()
	if _, err := tx.exec(`INSERT INTO event(cursor, at, refs) VALUES(?, ?, ?)`, head, now, string(b)); err != nil {
		return err
	}
	if err := tx.setMeta("head", strconv.FormatInt(head, 10)); err != nil {
		return err
	}
	_, err = tx.exec(`DELETE FROM event WHERE cursor <= ? OR at < ?`, head-s.opts.MaxEvents, now-s.opts.Retention.Milliseconds())
	return err
}

// wake releases everyone waiting in Changed.
func (s *Store) wake() {
	s.nmu.Lock()
	close(s.notify)
	s.notify = make(chan struct{})
	s.nmu.Unlock()
}

// Changed returns a channel that is closed after the next commit that
// produces an event batch. Followers read from their cursor when it closes.
func (s *Store) Changed() <-chan struct{} {
	s.nmu.Lock()
	defer s.nmu.Unlock()
	return s.notify
}
