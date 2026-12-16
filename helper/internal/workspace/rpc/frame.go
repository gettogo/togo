package rpc

import (
	"context"
	"encoding/json"

	jsonrpc "github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire"
)

// The bytes a reply and a notification add around what they carry, as
// encoding/json writes them for the rpc package.
var (
	replyWrap  = len(`{"jsonrpc":"2.0","id":,"result":}`)
	notifyWrap = len(`{"jsonrpc":"2.0","method":"` + wire.MethodWorkspaceEvent + `","params":}`)
)

// room is how many bytes a result may take in this call's reply frame,
// with the id measured as encoding/json writes it.
func room(ctx context.Context, maxFrame int) int {
	id, err := json.Marshal(jsonrpc.CallID(ctx))
	if err != nil {
		return 0
	}
	return maxFrame - replyWrap - len(id)
}

// encoded is a result encoded once, so its measured size is the size sent.
func encoded(v any) (json.RawMessage, error) {
	return json.Marshal(v)
}
