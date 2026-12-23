package store

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// SnapshotRequest asks for one page of the current state. Page is the Next
// of the previous page, empty for the first.
type SnapshotRequest struct {
	Page string
	// MaxBytes bounds the encoded items of one page; at least one item is
	// always returned. Zero means 512 KiB.
	MaxBytes int
	// Recent is how many of the newest messages of each conversation are
	// included. Zero means 50. Older ones are read with History.
	Recent int
	Inline int
	// Forms selects the negotiated forms.v1 view for the entire snapshot.
	Forms bool
	// Place selects the negotiated callplace.v1 view the same way.
	Place bool
}

// pageToken is where the next page starts. It carries the first page's
// cursor so every page of one snapshot shares it.
type pageToken struct {
	Epoch    string `json:"e"`
	Cursor   int64  `json:"c"`
	Section  int    `json:"s"`
	After    string `json:"a,omitempty"`
	Position int64  `json:"p,omitempty"`
	Forms    bool   `json:"f,omitempty"`
	Place    bool   `json:"w,omitempty"`
}

// The sections of a snapshot, in order. Messages come last because they are
// the largest.
var snapshotSections = []struct {
	kind, query string
}{
	{kindConversation, `SELECT id FROM conversation WHERE id > ? ORDER BY id LIMIT 64`},
	{kindDraft, `SELECT conversation FROM draft WHERE conversation > ? ORDER BY conversation LIMIT 64`},
	{kindRun, `SELECT id FROM (
		SELECT active_run AS id FROM conversation
		UNION SELECT run FROM request WHERE state IN ` + pendingRequest + `
		UNION SELECT (SELECT id FROM run WHERE conversation = c.id AND ended_at <> 0
			ORDER BY ended_at DESC, started_at DESC, id DESC LIMIT 1) FROM conversation c
	) WHERE id > ? AND id IN (SELECT id FROM run) ORDER BY id LIMIT 64`},
	{kindRequest, `SELECT id FROM request WHERE id > ? AND state IN ` + pendingRequest + ` ORDER BY id LIMIT 64`},
	{kindReceipt, `SELECT id FROM command WHERE id > ? AND state IN ('accepted', 'uncertain') ORDER BY id LIMIT 64`},
	{kindChange, `SELECT id FROM file_change WHERE id > ? ORDER BY id LIMIT 64`},
	{kindMessage, ""},
}

// Snapshot returns one page of conversations, drafts, active and last ended runs, pending
// requests, outstanding receipts and recent messages. Later pages read the
// state as it is then; the follower applies every batch after the shared
// cursor, which brings each record up to date. A page whose cursor is no
// longer followable is ErrPageExpired: start again.
func (s *Store) Snapshot(ctx context.Context, req SnapshotRequest) (workspace.Page, error) {
	if req.MaxBytes <= 0 {
		req.MaxBytes = 512 << 10
	}
	if req.Recent <= 0 {
		req.Recent = 50
	}
	tx, err := s.read.BeginTx(ctx, nil)
	if err != nil {
		return workspace.Page{}, unavailable("snapshot", err)
	}
	defer tx.Rollback()
	h, err := head(ctx, tx)
	if err != nil {
		return workspace.Page{}, unavailable("snapshot", err)
	}
	var tok pageToken
	if req.Page == "" {
		tok = pageToken{Epoch: s.epoch, Cursor: h, Forms: req.Forms, Place: req.Place}
	} else {
		if !decodeToken(req.Page, &tok) || tok.Epoch != s.epoch || tok.Forms != req.Forms || tok.Place != req.Place ||
			tok.Section < 0 || tok.Section >= len(snapshotSections) {
			return workspace.Page{}, ErrPageExpired
		}
		if ok, err := kept(ctx, tx, tok.Cursor, h); err != nil || !ok {
			if err != nil {
				return workspace.Page{}, unavailable("snapshot", err)
			}
			return workspace.Page{}, ErrPageExpired
		}
	}
	page := workspace.Page{Items: workspace.Items{}, Cursor: s.cursor(tok.Cursor)}
	size := 0
	for tok.Section < len(snapshotSections) {
		sec := snapshotSections[tok.Section]
		var refs []snapshotRef
		if sec.kind == kindMessage {
			refs, err = recentMessages(ctx, tx, tok, req.Recent)
		} else {
			var ids []string
			ids, err = queryStrings(ctx, tx, sec.query, tok.After)
			for _, id := range ids {
				refs = append(refs, snapshotRef{id: id, after: id})
			}
		}
		if err != nil {
			return workspace.Page{}, err
		}
		if len(refs) == 0 {
			tok.Section++
			tok.After, tok.Position = "", 0
			continue
		}
		for _, r := range refs {
			item, err := loadProjectedItem(tx, ctx, sec.kind, r.id, inlineOr(req.Inline), req.Forms, req.Place)
			if err != nil {
				return workspace.Page{}, err
			}
			b, err := json.Marshal(item)
			if err != nil {
				return workspace.Page{}, err
			}
			if len(page.Items) > 0 && size+len(b)+1 > req.MaxBytes {
				page.Next = encodeToken(tok)
				return page, nil
			}
			size += len(b) + 1
			page.Items = append(page.Items, item)
			tok.After, tok.Position = r.after, r.position
		}
	}
	return page, nil
}

type snapshotRef struct {
	id, after string
	position  int64
}

// recentMessages continues the message section: the newest recent messages
// of each conversation in turn, oldest first.
func recentMessages(ctx context.Context, tx *sql.Tx, tok pageToken, recent int) ([]snapshotRef, error) {
	conversations, err := queryStrings(ctx, tx, `SELECT id FROM conversation WHERE id >= ? ORDER BY id`, tok.After)
	if err != nil {
		return nil, err
	}
	for _, c := range conversations {
		var floor int64
		err := tx.QueryRowContext(ctx, `SELECT position FROM message WHERE conversation = ? ORDER BY position DESC
			LIMIT 1 OFFSET ?`, c, recent-1).Scan(&floor)
		if err != nil && err != sql.ErrNoRows {
			return nil, err
		}
		from := floor - 1
		if c == tok.After && tok.Position > from {
			from = tok.Position
		}
		rows, err := tx.QueryContext(ctx, `SELECT id, position FROM message WHERE conversation = ? AND position > ?
			ORDER BY position LIMIT 64`, c, from)
		if err != nil {
			return nil, err
		}
		var refs []snapshotRef
		for rows.Next() {
			r := snapshotRef{after: c}
			if err := rows.Scan(&r.id, &r.position); err != nil {
				rows.Close()
				return nil, err
			}
			refs = append(refs, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if len(refs) > 0 {
			return refs, nil
		}
	}
	return nil, nil
}
