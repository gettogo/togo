package api

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// SendText serves session.sendText. decorate fills a session's status and
// exit as the app sees them (the hub's Decorate); nil leaves what tmux
// reports. A refusal is -32006 with its reason. Text that was not
// submitted because the pane's screen gave no ground to press Enter is
// -32008 fallback with the reason in words, as harness.send gives it: the
// app shows it and the terminal.
func SendText(s *session.Service, decorate func([]session.Session) []session.Session) Method {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p wire.SessionSendTextParams
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		if managed, err := session.ValidateID(p.ID); err != nil {
			return nil, err
		} else if !managed {
			return nil, session.ErrNotManaged
		}
		if err := session.ValidateSendText(p.Text); err != nil {
			return nil, err
		}
		// The status is read for the row found under the pane's lock: a
		// row the hub leaves out (a start that ended or was replaced) is
		// refused, never sent on what tmux reports.
		seen := func(sess session.Session) (string, *wire.SessionExit, bool) {
			if decorate == nil {
				return sess.Status, nil, true
			}
			d := decorate([]session.Session{sess})
			if len(d) != 1 {
				return "", nil, false
			}
			return d[0].Status, d[0].Exit, true
		}
		err := s.SendTextSeen(ctx, p.ID, p.Text, p.Submit, seen)
		if refused, ok := errors.AsType[*session.ReplyRefusedError](err); ok {
			return nil, &CodeError{Code: rpc.CodeConflict, Data: map[string]string{"reason": refused.Reason}}
		}
		if withheld, ok := errors.AsType[*session.WithheldError](err); ok {
			return nil, &CodeError{Code: rpc.CodeRefused, Data: map[string]string{"reason": "fallback", "detail": "source", "message": withheld.Message}}
		}
		if err != nil {
			return nil, err
		}
		return struct{}{}, nil
	}
}
