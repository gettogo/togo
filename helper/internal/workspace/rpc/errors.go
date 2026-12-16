package rpc

import (
	"errors"
	"strings"

	jsonrpc "github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// The conflict reasons only a negotiated stream may see.
const (
	reasonCommandReused = "command_id_reused"
	reasonCursorExpired = "cursor_expired"
	reasonPageExpired   = "page_expired"
	reasonEpochChanged  = "epoch_changed"
)

// conflict is -32006 with a workspace reason. Every call that reaches it
// came through Handle, which already refused unnegotiated streams.
func conflict(reason string) *jsonrpc.Error {
	if !wire.WorkspaceConflictReason(true, reason) {
		return jsonrpc.NewError(jsonrpc.CodeInternal, nil)
	}
	return jsonrpc.NewError(jsonrpc.CodeConflict, map[string]string{"reason": reason})
}

func invalid(reason string) *jsonrpc.Error { return jsonrpc.InvalidParams(reason) }

func internal() *jsonrpc.Error { return jsonrpc.NewError(jsonrpc.CodeInternal, nil) }

// storeError answers a store failure. What reaches the client or the log
// is a fixed word for its class: store errors may wrap SQLite text, and
// nothing a conversation holds may leave in an error or a log line.
func (s *Server) storeError(op string, err error) *jsonrpc.Error {
	switch {
	case errors.Is(err, store.ErrCommandReused):
		return conflict(reasonCommandReused)
	case errors.Is(err, store.ErrCursorExpired):
		return conflict(reasonCursorExpired)
	case errors.Is(err, store.ErrPageExpired), errors.Is(err, store.ErrStaleRevision):
		// A pinned read whose revision moved on is a selection that no
		// longer exists: start it again from the record.
		return conflict(reasonPageExpired)
	case errors.Is(err, store.ErrNotFound):
		return jsonrpc.NewError(jsonrpc.CodeNotFound, nil)
	case errors.Is(err, store.ErrInvalid):
		// The store's text after the class names fields, never values.
		return invalid(strings.TrimPrefix(err.Error(), store.ErrInvalid.Error()+": "))
	case errors.Is(err, store.ErrUnavailable):
		s.logf("workspace: %s: the store cannot commit", op)
	default:
		s.logf("workspace: %s: unexpected store error", op)
	}
	return internal()
}
