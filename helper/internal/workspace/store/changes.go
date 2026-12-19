package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// The bytes never enter an event or a snapshot. BLOB length and substr
// measure bytes even for a patch with multi-byte text.
const schemaChanges = `
CREATE TABLE file_change(
 id TEXT PRIMARY KEY,
 conversation TEXT NOT NULL REFERENCES conversation(id),
 run TEXT NOT NULL REFERENCES run(id),
 path TEXT NOT NULL,
 base TEXT NOT NULL,
 patch BLOB NOT NULL,
 rev INTEGER NOT NULL,
 UNIQUE(run,path)) STRICT;
CREATE INDEX changes_by_conversation ON file_change(conversation);
CREATE INDEX messages_by_run ON message(run) WHERE item <> '';
`

const (
	MaxPatchBytes             = 4 << 20
	MaxConversationPatchBytes = 32 << 20
	maxRunFiles               = 128
	maxConversationFiles      = 1024
)

// ChangeRun identifies the source of the path mentions. The directory is
// known only to the terminal, never read from a tool or supplied by a client.
type ChangeRun struct {
	Conversation, Generation, Project, Native string
}

// ChangeFiles is a set of paths from a completed run. Keep the source
// identity private so publishing cannot redirect a capture to another run.
type ChangeFiles struct {
	source ChangeRun
	run    string
	paths  []string
}

func (f ChangeFiles) Paths() []string { return slices.Clone(f.paths) }

// A replay carries old ends and tool messages too. Only the latest
// completed turn can sample the folder, and only while no later turn
// is working in it. Check again after Git so an older read cannot win.
func (r ChangeRun) lookup(ctx context.Context, q querier) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT latest.id FROM conversation c JOIN run latest ON latest.id=(
 SELECT r.id FROM run r WHERE r.conversation=c.id AND r.generation=c.generation AND r.ended_at<>0 AND `+ownRun+`
 ORDER BY r.ended_at DESC, r.started_at DESC, r.id DESC LIMIT 1)
 WHERE c.id=? AND c.project=? AND c.generation=? AND c.superseded_by='' AND c.active_run='' AND latest.native=?`,
		r.Conversation, r.Project, r.Generation, r.Native).Scan(&id)
	return id, notFound(err)
}

// ChangeFiles reads the run's current file mentions. With no mentions
// and no previous capture there is nothing for the Git worker to do.
func (s *Store) ChangeFiles(ctx context.Context, r ChangeRun) (ChangeFiles, error) {
	tx, err := s.read.BeginTx(ctx, nil)
	if err != nil {
		return ChangeFiles{}, err
	}
	defer tx.Rollback()
	run, err := r.lookup(ctx, tx)
	if err != nil {
		return ChangeFiles{}, err
	}
	paths, err := mentionedFiles(ctx, tx, run, r.Conversation)
	if err != nil {
		return ChangeFiles{}, err
	}
	if len(paths) == 0 {
		var one int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM file_change WHERE run=? LIMIT 1`, run).Scan(&one); err != nil {
			return ChangeFiles{}, notFound(err)
		}
	}
	return ChangeFiles{source: r, run: run, paths: paths}, nil
}

func mentionedFiles(ctx context.Context, q querier, run, conversation string) ([]string, error) {
	// An agent can name a path more than once. A stable order also makes
	// the result deterministic at the retention limit.
	return queryStrings(ctx, q, `SELECT DISTINCT json_extract(f.value,'$.path') AS filename
 FROM message m, json_each(nullif(m.item,''),'$.tool.files') f
 WHERE m.run=? AND m.conversation=? AND m.item<>'' AND json_extract(nullif(m.item,''),'$.kind')='tool'
 AND length(CAST(json_extract(f.value,'$.path') AS BLOB)) BETWEEN 1 AND ? ORDER BY filename LIMIT ?`,
		run, conversation, wire.MaxWritePathBytes, maxRunFiles)
}

// RecordChanges replaces a run's previous capture. Nothing outside the
// original mentions may be published, even if a caller supplies more.
func (s *Store) RecordChanges(ctx context.Context, f ChangeFiles, base string, patches map[string]string) error {
	if len(patches) > 0 && !wire.ValidCommitHash(base) {
		return invalid("change needs a base commit")
	}
	return s.write(ctx, func(tx *wtx) error {
		run, err := f.source.lookup(ctx, tx.Tx)
		if err != nil {
			return err
		}
		if run != f.run {
			return ErrStaleReading
		}
		// A tool can correct its file list while Git is running.
		current, err := mentionedFiles(ctx, tx.Tx, run, f.source.Conversation)
		if err != nil {
			return err
		}
		if !slices.Equal(f.paths, current) {
			return ErrStaleReading
		}
		var used, count int
		if err := tx.row(`SELECT coalesce(sum(length(patch)),0),count(*) FROM file_change
 WHERE conversation=? AND run<>?`, f.source.Conversation, run).Scan(&used, &count); err != nil {
			return err
		}
		keep := map[string]bool{}
		for _, path := range f.paths {
			body := patches[path]
			if body == "" || len(body) > MaxPatchBytes || used+len(body) > MaxConversationPatchBytes || count >= maxConversationFiles || !utf8.ValidString(body) {
				continue
			}
			used += len(body)
			count++
			var id string
			err := tx.row(`INSERT INTO file_change(id,conversation,run,path,base,patch,rev) VALUES(?,?,?,?,?,?,1)
 ON CONFLICT(run,path) DO UPDATE SET base=excluded.base,patch=excluded.patch,rev=rev+1
 WHERE base<>excluded.base OR patch<>excluded.patch RETURNING id`,
				tx.s.opts.NewID(), f.source.Conversation, run, path, base, []byte(body)).Scan(&id)
			if err == nil {
				tx.touch(kindChange, id)
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			keep[path] = true
		}
		old, err := tx.strings(`SELECT path FROM file_change WHERE run=?`, run)
		if err != nil {
			return err
		}
		for _, path := range old {
			if keep[path] {
				continue
			}
			var id string
			var n int64
			if err := tx.row(`DELETE FROM file_change WHERE run=? AND path=? RETURNING id,rev`, run, path).Scan(&id, &n); err != nil {
				return err
			}
			tx.removeChange(id, n)
		}
		return nil
	})
}

func (tx *wtx) removeChange(id string, n int64) {
	if tx.removed == nil {
		tx.removed = map[ref]string{}
	}
	tx.removed[ref{kindChange, id}] = rev(n + 1)
	tx.touch(kindChange, id)
}

func (tx *wtx) clearChanges(conversation string) error {
	rows, err := tx.QueryContext(tx.ctx, `DELETE FROM file_change WHERE conversation=? RETURNING id,rev`, conversation)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var n int64
		if err := rows.Scan(&id, &n); err != nil {
			return err
		}
		tx.removeChange(id, n)
	}
	return rows.Err()
}

func loadChange(q querier, ctx context.Context, id string) (workspace.Item, error) {
	var n int64
	var c workspace.Change
	err := q.QueryRowContext(ctx, `SELECT conversation,run,path,base,rev FROM file_change WHERE id=?`, id).Scan(
		&c.ConversationID, &c.RunID, &c.Path, &c.Base, &n)
	c.Identity = workspace.Identity{Kind: kindChange, ID: id, Rev: rev(n)}
	c.Head = "worktree"
	c.PatchRef = id + "." + c.Rev
	return &c, notFound(err)
}
