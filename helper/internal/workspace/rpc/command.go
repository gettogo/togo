package rpc

import (
	"context"
	"encoding/json"

	jsonrpc "github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// commandHook, when set by a test, runs as a command is about to commit.
var commandHook func()

// command hands one command to the store's writer. Nothing here orders or
// locks commands: the store commits them one at a time, so a stop or an
// answer waits only for the transaction in progress, never for a read, a
// follower or another stream's client. Nothing is delivered to an agent
// here; a command that needs one is accepted and stays queued, and its
// receipt says so.
func (s *Server) command(ctx context.Context, db *store.Store, params json.RawMessage) (any, *jsonrpc.Error) {
	var c workspace.Command
	if !decodeStrict(params, &c) {
		return nil, invalid("the command does not match workspace.command")
	}
	if c.CommandID == "" {
		return nil, invalid("commandId is required")
	}
	in, err := store.IntentFrom(c)
	if err != nil {
		return nil, s.storeError("command", err)
	}
	if !s.admit(&s.commands) {
		// The daemon is stopping; nothing was written, so the client may
		// send it again once it reconnects.
		return nil, internal()
	}
	defer s.commands.Done()
	if commandHook != nil {
		commandHook()
	}
	// A commit that has begun finishes even when the client leaves or the
	// daemon begins to stop: the client may already count on it.
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), commitWait)
	defer cancel()
	receipt, err := db.Accept(cctx, principal, c.CommandID, in)
	if err != nil {
		return nil, s.storeError("command", err)
	}
	return &receipt, nil
}
