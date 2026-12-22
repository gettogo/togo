package store

import (
	"context"
	"database/sql"
	"slices"

	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// markNames are the sixteen project marks. Each also names a colour, the
// one drawn with that mark first; the clients hold the shapes and colours.
var markNames = []string{"atlas", "harbor", "ledger", "meadow", "portico", "brook", "loom", "relay",
	"quarry", "petal", "kite", "grove", "pulse", "tide", "frame", "swiftlet"}

// MarkNames returns the names a project mark and its tint may take.
func MarkNames() []string { return slices.Clone(markNames) }

func knownMark(name string) bool { return slices.Contains(markNames, name) }

// pairOrder lists every pair of mark and colour in the order they are
// given: round r takes each mark in turn with the colour 7r places on, so
// round 0 is each mark in its own colour and every round after it moves
// each mark to a colour of another family. Seven and sixteen share no
// factor, so the sixteen rounds hold every pair once.
var pairOrder = func() []workspace.ProjectMark {
	out := make([]workspace.ProjectMark, 0, len(markNames)*len(markNames))
	for r := range markNames {
		for m := range markNames {
			out = append(out, workspace.ProjectMark{Mark: markNames[m], Tint: markNames[(m+7*r)%len(markNames)]})
		}
	}
	return out
}()

// choosePair picks the pair for a new project from how often each pair is
// in use: a mark nobody uses, in its own colour; else the pair used least,
// the first in pairOrder among equals. It reads no clock and no chance.
func choosePair(used map[workspace.ProjectMark]int) workspace.ProjectMark {
	marks := map[string]bool{}
	for p, n := range used {
		if n > 0 {
			marks[p.Mark] = true
		}
	}
	for _, m := range markNames {
		if !marks[m] {
			return workspace.ProjectMark{Mark: m, Tint: m}
		}
	}
	best := pairOrder[0]
	for _, p := range pairOrder[1:] {
		if used[p] < used[best] {
			best = p
		}
	}
	return best
}

type execQuerier interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// givePair stores a pair for a project that has none, and says whether it did.
func givePair(ctx context.Context, q execQuerier, project string) (bool, error) {
	if project == "" {
		return false, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT mark, tint, COUNT(*) FROM project_mark GROUP BY mark, tint`)
	if err != nil {
		return false, err
	}
	used := map[workspace.ProjectMark]int{}
	for rows.Next() {
		var p workspace.ProjectMark
		var n int
		if err := rows.Scan(&p.Mark, &p.Tint, &n); err != nil {
			rows.Close()
			return false, err
		}
		used[p] = n
	}
	if err := rows.Close(); err != nil {
		return false, err
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	p := choosePair(used)
	res, err := q.ExecContext(ctx, `INSERT INTO project_mark(project, mark, tint) VALUES(?,?,?) ON CONFLICT(project) DO NOTHING`,
		project, p.Mark, p.Tint)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// giveMark gives a project its pair in the transaction that first records
// it. A project that has one keeps it.
func (tx *wtx) giveMark(project string) error {
	_, err := givePair(tx.ctx, tx.Tx, project)
	return err
}

// markExisting gives every project recorded before marks existed its pair,
// in the order its first conversation was recorded. When it gave any, each
// conversation has a new revision and a follower reads a new snapshot, as
// its history cannot say what changed.
func markExisting(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT project FROM conversation GROUP BY project ORDER BY MIN(rowid)`)
	if err != nil {
		return err
	}
	var projects []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return err
		}
		projects = append(projects, p)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	given := false
	for _, p := range projects {
		ok, err := givePair(ctx, tx, p)
		if err != nil {
			return err
		}
		given = given || ok
	}
	if !given {
		return nil
	}
	_, err = tx.ExecContext(ctx, `UPDATE conversation SET rev = rev + 1;
DELETE FROM event;
INSERT INTO meta(name, value) VALUES('head', '1') ON CONFLICT(name) DO UPDATE SET value = CAST(value AS INTEGER) + 1;`)
	return err
}

// setMark is a person's choice of pair for a project. Every conversation of
// the project changes with it, so each client hears of it.
func (s *Store) setMark(tx *wtx, c *command, in SetMark) error {
	var mark, tint string
	err := tx.row(`SELECT mark, tint FROM project_mark WHERE project = ?`, in.ProjectID).Scan(&mark, &tint)
	if err == sql.ErrNoRows {
		return tx.refuse(c, reasonNotFound, "")
	}
	if err != nil {
		return err
	}
	if mark != in.Mark || tint != in.Tint {
		if _, err := tx.exec(`UPDATE project_mark SET mark = ?, tint = ? WHERE project = ?`, in.Mark, in.Tint, in.ProjectID); err != nil {
			return err
		}
		ids, err := tx.strings(`UPDATE conversation SET rev = rev + 1 WHERE project = ? RETURNING id`, in.ProjectID)
		if err != nil {
			return err
		}
		tx.projectsChanged = true
		for _, id := range ids {
			tx.touch(kindConversation, id)
		}
	}
	c.State = stateApplied
	return tx.insertCommand(c)
}

// projectMark is what a conversation sends: nothing unless both names are known.
func projectMark(mark, tint string) *workspace.ProjectMark {
	if !knownMark(mark) || !knownMark(tint) {
		return nil
	}
	return &workspace.ProjectMark{Mark: mark, Tint: tint}
}

// ProjectChanges wakes the terminal worker after a committed change to an
// existing project's name or mark. A busy reader needs only the latest.
func (s *Store) ProjectChanges() <-chan struct{} { return s.projects }

// SessionProject reads the same projection as workspace.read. A conversation
// that moved to another session or merged no longer speaks for this one.
func (s *Store) SessionProject(ctx context.Context, id, session string) (wire.SessionProject, error) {
	item, err := loadConversation(s.read, ctx, id)
	if err != nil {
		return wire.SessionProject{}, err
	}
	c := item.(*workspace.Conversation)
	if c.Route != "terminal" || c.SessionID != session || c.Availability != "online" || c.SupersededBy != "" {
		return wire.SessionProject{}, nil
	}
	// rememberProject admits only safe folder names of at most 255 bytes.
	return wire.SessionProject{ProjectName: c.ProjectName, ProjectMark: c.ProjectMark}, nil
}
