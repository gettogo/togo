package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source/httpsrc"
	"github.com/gettogo/togo/helper/internal/harness/source/rpc"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// runCall sends an http or rpc route through that kind's runner, on the
// session's helper-assigned endpoint.
func (e *Engine) runCall(ctx context.Context, s *sess, act spec.Action, kind string, block any, data map[string]any) (harness.ActionResult, error) {
	r, ok := harness.LookupRunner(kind)
	if !ok || s.env.Endpoint == "" && s.env.Vars["port"] == "" && s.env.Vars["socket"] == "" {
		return harness.ActionResult{Result: harness.ResultFallback}, nil
	}
	raw, err := json.Marshal(block)
	if err != nil {
		return harness.ActionResult{}, err
	}
	rendered, err := RenderJSON(raw, data)
	if err != nil {
		return harness.ActionResult{Result: harness.ResultFailed, Reason: harness.ReasonNotSent, Message: "The request could not be built"}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, maxTimeout)
	defer cancel()
	// A process can die between writing a reply and seeing the result.
	// Keep the mark through ambiguous failures, never release it in a defer.
	var confirmed func()
	if store, ok := e.cfg.Approvals.(httpAnswers); ok && kind == spec.KindHTTP && s.openCode2() && insideAnswer(ctx) {
		target, _ := data["target"].(string)
		confirmed, err = store.BeginHTTPAnswer(ctx, s.id, openCodeScope(target))
		if err != nil {
			return rejectedHandoff(err), nil
		}
	}
	if _, err := r.Fetch(ctx, harness.SourceSpec{Name: "action", Kind: kind, Raw: rendered}, s.env); err != nil {
		e.cfg.Logf("harness: %s %s action (%s): %v", s.ad.Adapter.Adapter, kind, act.Stability, err)
		if confirmed != nil && !openCodeRejected(err) {
			return harness.ActionResult{Result: harness.ResultFailed, Reason: harness.ReasonDoubt,
				Message: "The answer may have reached this question. Check the terminal"}, nil
		}
		res := harness.ActionResult{Result: harness.ResultFailed, Message: "The harness refused the change"}
		if confirmed != nil {
			confirmed()
			res.Reason = harness.ReasonNotSent
		}
		return res, nil
	}
	if confirmed != nil {
		confirmed()
	}
	e.verify(ctx, s, act.Verify, data)
	return harness.ActionResult{Result: harness.ResultApplied, Message: act.Note}, nil
}

// A validation refusal permits correction. A lost response, even a
// server error after the write, does not prove the answer was refused.
func openCodeRejected(err error) bool {
	var status *httpsrc.StatusError
	if errors.As(err, &status) {
		switch status.Code {
		case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound,
			http.StatusMethodNotAllowed, http.StatusUnprocessableEntity:
			return true
		}
	}
	var op *net.OpError
	return errors.Is(err, httpsrc.ErrBadPath) || errors.Is(err, httpsrc.ErrNotLoopback) ||
		errors.As(err, &op) && op.Op == "dial"
}

// rpcAnswerer is the rpc runner's way to answer a server request the
// harness sent (a Codex approval or question), named by target.
type rpcAnswerer interface {
	Answer(ctx context.Context, env harness.Env, target string, args map[string]json.RawMessage) error
}

func (e *Engine) rpcReply(ctx context.Context, s *sess, args map[string]any) (harness.ActionResult, error) {
	r, ok := harness.LookupRunner("rpc")
	ans, isAnswerer := r.(rpcAnswerer)
	if !ok || !isAnswerer {
		return harness.ActionResult{Result: harness.ResultFallback}, nil
	}
	target, _ := args["target"].(string)
	raw := map[string]json.RawMessage{}
	for k, v := range args {
		if k == "target" {
			continue
		}
		b, err := json.Marshal(v)
		if err != nil {
			return harness.ActionResult{}, invalidArgs("args must be JSON")
		}
		raw[k] = b
	}
	var release func()
	var writing bool
	var beginErr error
	ctx = rpc.BeforeAnswerWrite(ctx, func() error {
		release, beginErr = e.beginHandoff(ctx, s.id)
		return beginErr
	}, func() { writing = true })
	if err := ans.Answer(ctx, s.env, target, raw); err != nil {
		if writing {
			return harness.ActionResult{Result: harness.ResultFailed, Reason: harness.ReasonDoubt,
				Message: "The answer may have reached this question. Check the terminal"}, nil
		}
		if beginErr != nil {
			return rejectedHandoff(beginErr), nil
		}
		if release != nil {
			release()
		}
		if err == rpc.ErrNoRequest {
			return harness.ActionResult{Result: harness.ResultFailed, Message: "The question changed", Reason: harness.ReasonChanged}, nil
		}
		e.cfg.Logf("harness: %s answer: %v", s.ad.Adapter.Adapter, err)
		return harness.ActionResult{Result: harness.ResultFailed, Reason: harness.ReasonNotSent, Message: "The answer was not accepted"}, nil
	}
	return harness.ActionResult{Result: harness.ResultApplied}, nil
}
