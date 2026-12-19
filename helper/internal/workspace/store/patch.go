package store

import (
	"context"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// PatchRequest reads bytes of the stored revision, never the file on disk.
type PatchRequest struct {
	ChangeID, ChangeRev, Page string
	ChunkBytes                int
}

type patchPage struct {
	Epoch  string
	ID     string
	Rev    string
	Offset int
}

func (s *Store) Patch(ctx context.Context, req PatchRequest) (workspace.Page, error) {
	token := patchPage{Epoch: s.epoch, ID: req.ChangeID, Rev: req.ChangeRev}
	if req.Page != "" {
		var next patchPage
		if !decodeToken(req.Page, &next) || next.Epoch != token.Epoch || next.ID != token.ID || next.Rev != token.Rev || next.Offset <= 0 || next.Offset >= MaxPatchBytes {
			return workspace.Page{}, ErrPageExpired
		}
		token = next
	}
	size := req.ChunkBytes
	if size <= 0 {
		size = 256 << 10
	}
	size = min(size, MaxPatchBytes)
	tx, err := s.read.BeginTx(ctx, nil)
	if err != nil {
		return workspace.Page{}, unavailable("patch", err)
	}
	defer tx.Rollback()
	var n int64
	var length int
	var data []byte
	// Read only this page plus the start of the next character. A small
	// negotiated frame must not require reading the full patch on each page.
	err = tx.QueryRowContext(ctx, `SELECT rev,length(patch),substr(patch,?,?) FROM file_change WHERE id=?`,
		token.Offset+1, size+utf8.UTFMax, req.ChangeID).Scan(&n, &length, &data)
	if err != nil {
		return workspace.Page{}, notFound(err)
	}
	if rev(n) != req.ChangeRev {
		return workspace.Page{}, ErrStaleRevision
	}
	if token.Offset >= length || len(data) == 0 || !utf8.RuneStart(data[0]) {
		return workspace.Page{}, ErrPageExpired
	}
	count := chunkEnd(string(data), size)
	h, err := head(ctx, tx)
	if err != nil {
		return workspace.Page{}, err
	}
	page := workspace.Page{Cursor: s.cursor(h), Items: workspace.Items{&workspace.Chunk{Kind: "patch", Text: string(data[:count])}}}
	token.Offset += count
	if token.Offset < length {
		page.Next = encodeToken(token)
	}
	return page, nil
}
