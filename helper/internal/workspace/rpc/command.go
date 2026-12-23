package rpc

import (
	"context"
	"encoding/json"
	"errors"

	jsonrpc "github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// commandHook, when set by a test, runs as a command is about to commit.
var commandHook func()

// Delivery makes the admission decision and returns the committed receipt.
type Delivery interface {
	Command(context.Context, string, string, store.Intent) (workspace.Receipt, error)
}

func (s *Server) command(ctx context.Context, db *store.Store, params json.RawMessage, forms, place bool) (any, *jsonrpc.Error) {
	check := checkCommand
	if forms {
		check = validateFormCommand
	}
	if reason := check(params); reason != "" {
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
	if a, ok := in.(store.Answer); ok {
		a.Legacy, a.PlaceUnseen = !forms, !place
		in = a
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
	s.mu.Lock()
	delivery, current := s.delivery, s.st
	s.mu.Unlock()
	if current != db {
		return nil, conflict(reasonEpochChanged)
	}
	var receipt workspace.Receipt
	if delivery != nil {
		receipt, err = delivery.Command(cctx, principal, c.CommandID, in)
	} else {
		receipt, err = db.Accept(cctx, principal, c.CommandID, in)
	}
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

// scheduleCommand peeks only at routing fields. The handler still checks
// the full command before admission. Both immediate and queued sends share
// the conversation's arrival order. Stop can overtake either of them.
func (s *Server) scheduleCommand(method string, params json.RawMessage) (string, bool) {
	if method != wire.MethodWorkspaceCommand {
		return "", false
	}
	var head struct {
		Op             string `json:"op"`
		ConversationID string `json:"conversationId"`
	}
	if json.Unmarshal(params, &head) == nil {
		switch head.Op {
		case "stop":
			return "", true
		case "send":
			// Shutdown refuses new commands immediately, even while it
			// waits for a previous send in this conversation to finish.
			if s.Available() {
				return head.ConversationID, false
			}
		}
	}
	return "", false
}
