package rpc

import (
	"context"
	"encoding/json"
	"errors"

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
	if reason := checkCommand(params); reason != "" {
		return nil, invalid(reason)
	}
	var c workspace.Command
	if !decodeStrict(params, &c) {
		return nil, invalid("the command does not match workspace.command")
	}
	if tooLarge(c) {
		return nil, invalid("too_large")
	}
	in, err := store.IntentFrom(c)
	if err != nil {
		return nil, s.storeError("command", err)
	}
	if c.Op == "start" && !s.offers(c.Agent, c.Route) {
		// A start accepted while the route was offered keeps its receipt.
		if _, err := db.ReadReceipt(ctx, c.CommandID); errors.Is(err, store.ErrNotFound) {
			return nil, invalid("the route is not offered")
		} else if err != nil {
			return nil, s.storeError("command", err)
		}
	}
	if !s.admit(&s.commands) {
		// The daemon is stopping; nothing was written, so the client may
		// send it again once it reconnects.
		return nil, internal()
	}
	// The command counts against shutdown until its reply is written or
	// has failed, so a stopping daemon does not cut off its answer.
	if !jsonrpc.AfterReply(ctx, func(bool) { s.commands.Done() }) {
		defer s.commands.Done()
	}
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

func (s *Server) offers(agent, route string) bool {
	for _, r := range s.routes {
		if r.Agent == agent && r.Route == route {
			return true
		}
	}
	return false
}
