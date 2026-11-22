package e2ehost

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/gettogo/togo/helper/internal/rpc"
)

// callTimeout bounds one helper call, including starting the daemon.
const callTimeout = 30 * time.Second

type rpcReply struct {
	ID     int             `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    any    `json:"data"`
	} `json:"error"`
}

// Call runs one JSON-RPC method on the staged helper the way the app does:
// `togo serve --stdio` with the framed protocol, after a hello. Serving
// starts the helper's daemon when none runs. result may be nil.
func (r *Runner) Call(ctx context.Context, method string, params, result any) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	cmd, err := r.Togo(ctx, "serve", "--stdio")
	if err != nil {
		return err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		stdin.Close()
		cmd.Wait()
	}()
	next := 0
	call := func(method string, params, result any) error {
		next++
		req, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": next, "method": method, "params": params})
		if err != nil {
			return err
		}
		if err := rpc.WriteFrame(stdin, req); err != nil {
			return fmt.Errorf("%s: write: %w (stderr %q)", method, err, stderr.String())
		}
		for {
			payload, err := rpc.ReadFrame(stdout)
			if err != nil {
				return fmt.Errorf("%s: read: %w (stderr %q)", method, err, stderr.String())
			}
			var rep rpcReply
			if json.Unmarshal(payload, &rep) != nil || rep.ID != next {
				continue // a notification
			}
			if rep.Error != nil {
				return fmt.Errorf("%s: error %d %s %v", method, rep.Error.Code, rep.Error.Message, rep.Error.Data)
			}
			if result != nil {
				return json.Unmarshal(rep.Result, result)
			}
			return nil
		}
	}
	if err := call("hello", map[string]any{
		"protocol":     1,
		"client":       map[string]string{"name": "togo-e2e-host", "version": "0"},
		"capabilities": []string{},
	}, nil); err != nil {
		return err
	}
	if method == "hello" {
		return nil
	}
	return call(method, params, result)
}
