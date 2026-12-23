package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// DefaultInline is the largest plain message body sent inside a record;
// a longer one is read in pages by reference.
const DefaultInline = 16 << 10

func (s *Store) cursor(seq int64) string { return s.epoch + "." + strconv.FormatInt(seq, 10) }

// parseCursor accepts only cursors of this epoch, so a client can never
// carry a position from one history into another.
func (s *Store) parseCursor(c string) (int64, bool) {
	epoch, seq, ok := strings.Cut(c, ".")
	if !ok || epoch != s.epoch {
		return 0, false
	}
	n, err := strconv.ParseInt(seq, 10, 64)
	return n, err == nil && n >= 0
}

func head(ctx context.Context, q querier) (int64, error) {
	var h int64
	err := q.QueryRowContext(ctx, `SELECT CAST(value AS INTEGER) FROM meta WHERE name = 'head'`).Scan(&h)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return h, err
}

// Head returns the newest cursor. A follower that compares it with its own
// notices a lost last batch without waiting for more traffic.
func (s *Store) Head(ctx context.Context) (string, error) {
	h, err := head(ctx, s.read)
	return s.cursor(h), unavailable("head", err)
}

// kept reports whether every batch after seq is still stored.
func kept(ctx context.Context, q querier, seq, h int64) (bool, error) {
	if seq > h {
		return false, nil
	}
	if seq == h {
		return true, nil
	}
	var oldest sql.NullInt64
	if err := q.QueryRowContext(ctx, `SELECT MIN(cursor) FROM event`).Scan(&oldest); err != nil {
		return false, err
	}
	return oldest.Valid && oldest.Int64 <= seq+1, nil
}

// FollowRequest asks for everything after a cursor. MaxBytes, when set,
// bounds the encoded records of the batch. Cursors name shared revisions.
// A change to Forms or Place requires a fresh snapshot before following again.
type FollowRequest struct {
	After    string
	MaxBytes int
	Inline   int
	Forms    bool
	Place    bool
}

// Follow returns one batch that brings a follower from its cursor to the
// head: the current complete record of everything changed since, read in
// one transaction, so every reference inside it resolves. It returns nil
// when nothing has changed. A cursor from another epoch, or older than the
// kept batches, is ErrCursorExpired. A batch over MaxBytes is
// ErrBatchTooLarge, found while it is built and before the rest is read;
// the follower then needs a new snapshot.
func (s *Store) Follow(ctx context.Context, req FollowRequest) (*workspace.Event, error) {
	after, ok := s.parseCursor(req.After)
	if !ok {
		return nil, ErrCursorExpired
	}
	tx, err := s.read.BeginTx(ctx, nil)
	if err != nil {
		return nil, unavailable("follow", err)
	}
	defer tx.Rollback()
	h, err := head(ctx, tx)
	if err != nil {
		return nil, unavailable("follow", err)
	}
	if ok, err := kept(ctx, tx, after, h); err != nil || !ok {
		if err != nil {
			return nil, unavailable("follow", err)
		}
		return nil, ErrCursorExpired
	}
	if after == h {
		return nil, nil
	}
	refs, err := changedSince(ctx, tx, after)
	if err != nil {
		return nil, err
	}
	ev := &workspace.Event{Previous: s.cursor(after), Cursor: s.cursor(h), Put: workspace.Items{}, Remove: []workspace.Identity{}}
	size := 0
	for _, r := range refs {
		var record any = r
		if r.Rev != "" {
			ev.Remove = append(ev.Remove, r)
		} else {
			item, err := loadProjectedItem(tx, ctx, r.Kind, r.ID, inlineOr(req.Inline), req.Forms, req.Place)
			if err == ErrNotFound {
				continue
			}
			if err != nil {
				return nil, err
			}
			ev.Put = append(ev.Put, item)
			record = item
		}
		if req.MaxBytes > 0 {
			b, err := json.Marshal(record)
			if err != nil {
				return nil, err
			}
			if size += len(b) + 1; size > req.MaxBytes {
				return nil, ErrBatchTooLarge
			}
		}
	}
	return ev, nil
}

// changedSince names every record changed after a cursor once, in the
// order of its first change.
func changedSince(ctx context.Context, tx *sql.Tx, after int64) ([]workspace.Identity, error) {
	rows, err := tx.QueryContext(ctx, `SELECT refs FROM event WHERE cursor > ? ORDER BY cursor`, after)
	if err != nil {
		return nil, unavailable("follow", err)
	}
	defer rows.Close()
	seen := map[ref]int{}
	var out []workspace.Identity
	for rows.Next() {
		var b string
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		var refs [][3]string
		if err := json.Unmarshal([]byte(b), &refs); err != nil {
			return nil, err
		}
		for _, r := range refs {
			k := ref{r[0], r[1]}
			i, exists := seen[k]
			if !exists {
				i = len(out)
				seen[k] = i
				out = append(out, workspace.Identity{Kind: r[0], ID: r[1]})
			}
			out[i].Rev = r[2]
		}
	}
	return out, rows.Err()
}

func inlineOr(n int) int {
	if n <= 0 {
		return DefaultInline
	}
	return n
}

// ReadReceipt returns the current receipt of a command.
func (s *Store) ReadReceipt(ctx context.Context, commandID string) (workspace.Receipt, error) {
	r, err := loadReceipt(s.read, ctx, commandID)
	if err != nil && err != ErrNotFound {
		err = unavailable("receipt", err)
	}
	return r, err
}

// HistoryRequest pages through a conversation's messages. Before and after
// exclude the anchor; without one they start at the newest or the oldest end.
type HistoryRequest struct {
	// Place selects the callplace.v1 view (FollowRequest).
	Place          bool
	ConversationID string
	Direction      string
	MessageID      string
	Limit          int
	Inline         int
}

// History returns up to Limit messages in position order.
func (s *Store) History(ctx context.Context, req HistoryRequest) (workspace.Page, error) {
	if req.ConversationID == "" || (req.Direction != "before" && req.Direction != "after") {
		return workspace.Page{}, invalid("history needs a conversation and a direction")
	}
	if req.Limit <= 0 || req.Limit > 500 {
		req.Limit = 50
	}
	tx, err := s.read.BeginTx(ctx, nil)
	if err != nil {
		return workspace.Page{}, unavailable("history", err)
	}
	defer tx.Rollback()
	anchor := int64(-1)
	if req.MessageID != "" {
		if err := tx.QueryRowContext(ctx, `SELECT position FROM message WHERE id = ? AND conversation = ?`,
			req.MessageID, req.ConversationID).Scan(&anchor); err != nil {
			return workspace.Page{}, notFound(err)
		}
	}
	var q string
	switch {
	case req.Direction == "before" && anchor < 0:
		q = `SELECT id FROM (SELECT id, position FROM message WHERE conversation = ? ORDER BY position DESC LIMIT ?) ORDER BY position`
	case req.Direction == "before":
		q = `SELECT id FROM (SELECT id, position FROM message WHERE conversation = ? AND position < ? ORDER BY position DESC LIMIT ?) ORDER BY position`
	case anchor < 0:
		q = `SELECT id FROM message WHERE conversation = ? ORDER BY position LIMIT ?`
	default:
		q = `SELECT id FROM message WHERE conversation = ? AND position > ? ORDER BY position LIMIT ?`
	}
	args := []any{req.ConversationID}
	if anchor >= 0 {
		args = append(args, anchor)
	}
	ids, err := queryStrings(ctx, tx, q, append(args, req.Limit)...)
	if err != nil {
		return workspace.Page{}, err
	}
	h, err := head(ctx, tx)
	if err != nil {
		return workspace.Page{}, err
	}
	page := workspace.Page{Items: workspace.Items{}, Cursor: s.cursor(h)}
	for _, id := range ids {
		item, err := loadProjectedItem(tx, ctx, kindMessage, id, inlineOr(req.Inline), false, req.Place)
		if err != nil {
			return workspace.Page{}, err
		}
		page.Items = append(page.Items, item)
	}
	return page, nil
}

func queryStrings(ctx context.Context, q querier, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// BodyRequest reads one message body in chunks at a pinned revision.
type BodyRequest struct {
	MessageID, MessageRev, Page string
	ChunkBytes                  int
}

// Body returns the next chunk of a body. Chunks end on a character
// boundary. A revision that has changed since is ErrStaleRevision: restart.
func (s *Store) Body(ctx context.Context, req BodyRequest) (workspace.Page, error) {
	if req.ChunkBytes <= 0 {
		req.ChunkBytes = 256 << 10
	}
	offset := 0
	if req.Page != "" {
		n, err := strconv.Atoi(req.Page)
		if err != nil || n < 0 {
			return workspace.Page{}, ErrPageExpired
		}
		offset = n
	}
	tx, err := s.read.BeginTx(ctx, nil)
	if err != nil {
		return workspace.Page{}, unavailable("body", err)
	}
	defer tx.Rollback()
	var n int64
	var body string
	if err := tx.QueryRowContext(ctx, `SELECT rev, body FROM message WHERE id = ?`, req.MessageID).Scan(&n, &body); err != nil {
		return workspace.Page{}, notFound(err)
	}
	if rev(n) != req.MessageRev {
		return workspace.Page{}, ErrStaleRevision
	}
	if offset > len(body) || (offset < len(body) && !utf8.RuneStart(body[offset])) {
		return workspace.Page{}, ErrPageExpired
	}
	end := offset + chunkEnd(body[offset:], req.ChunkBytes)
	h, err := head(ctx, tx)
	if err != nil {
		return workspace.Page{}, err
	}
	page := workspace.Page{Items: workspace.Items{&workspace.Chunk{Kind: "body", Text: body[offset:end]}}, Cursor: s.cursor(h)}
	if end < len(body) {
		page.Next = strconv.Itoa(end)
	}
	return page, nil
}

// chunkEnd stops before a split character. Even a one-byte budget
// makes progress over a multi-byte rune.
func chunkEnd(body string, size int) int {
	end := min(size, len(body))
	for end < len(body) && end > 0 && !utf8.RuneStart(body[end]) {
		end--
	}
	if end == 0 && len(body) > 0 {
		_, end = utf8.DecodeRuneInString(body)
	}
	return end
}

func encodeToken(v any) string {
	b, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeToken(s string, v any) bool {
	b, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil && json.Unmarshal(b, v) == nil
}
