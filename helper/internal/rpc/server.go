package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"runtime/debug"
	"sync"
	"time"
)

// protocolVersion is the only protocol version this helper speaks.
const protocolVersion = 1

// Handler serves every method except hello, which Serve answers itself.
type Handler interface {
	Handle(ctx context.Context, method string, params json.RawMessage) (any, *Error)
}

// HelperInfo describes this helper in the hello result.
type HelperInfo struct {
	Version      string
	OS           string
	Arch         string
	Hostname     string
	Capabilities []string
	// Concurrent lists methods whose handlers may block (local.ask), so each
	// call runs on its own goroutine instead of holding up later requests.
	Concurrent []string
	// Optional lists capabilities served only to streams that ask for them.
	// Their methods always run off the read loop, within their own bound.
	Optional []Optional
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
	hooks   *replyHooks
}

type helloParams struct {
	Protocol *int `json:"protocol"`
}

type helloResult struct {
	Protocol     int         `json:"protocol"`
	Helper       helloHelper `json:"helper"`
	Capabilities []string    `json:"capabilities"`
}

type helloHelper struct {
	Version  string `json:"version"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Hostname string `json:"hostname"`
}

// Serve reads framed JSON-RPC requests from r and writes responses to w until
// r reaches a clean EOF, in which case it returns nil. Requests are handled
// one at a time in arrival order, except methods listed in info.Concurrent,
// which run on their own goroutine so a blocking handler does not stall the
// stream. Calls other than hello get -32002 until a hello with a supported
// protocol version succeeds. Handlers reach the stream through ConnFrom.
//
// An oversized or truncated frame leaves the stream unframed, so Serve stops
// without replying and returns ErrFrameTooLarge or io.ErrUnexpectedEOF.
//
// When the stream ends, Serve closes the Conn before canceling handlers,
// then waits for concurrent handlers to return.
func Serve(ctx context.Context, r io.Reader, w io.Writer, h Handler, info HelperInfo) error {
	ctx, cancel := context.WithCancel(ctx)
	conn := newConn(w)
	ctx = withConn(ctx, conn)
	var inflight sync.WaitGroup
	defer func() {
		conn.close()
		cancel()
		inflight.Wait()
	}()

	opts := newOptionals(info)
	concurrent := make(map[string]bool, len(info.Concurrent))
	for _, m := range info.Concurrent {
		concurrent[m] = true
	}
	ready := false
	for {
		payload, err := ReadFrame(r)
		if errors.Is(err, io.EOF) {
			conn.clientGone()
			// The client is done sending. Quick calls still running off
			// the loop (a read moved off it so it never blocks Approve)
			// get a moment to reply; a call that blocks on the user is
			// cancelled by the deferred cancel.
			drained := make(chan struct{})
			go func() { inflight.Wait(); close(drained) }()
			select {
			case <-drained:
			case <-time.After(eofGrace):
			}
			return conn.writeErr()
		}
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		req, resp, done := parse(payload, info, opts, conn, &ready)
		if lane := opts.byMethod[req.Method]; !done && lane != nil {
			// At the bound the loop waits for a slot instead of reading on,
			// which bounds what one stream can hold however it behaves.
			select {
			case lane.slots <- struct{}{}:
			case <-conn.broken:
				return conn.writeErr()
			case <-ctx.Done():
				return ctx.Err()
			}
			var turn chan struct{}
			admitted := true
			if lane.queued[req.Method] {
				turn, admitted = lane.fifo.take()
			}
			inflight.Go(func() {
				defer func() { <-lane.slots }()
				switch {
				case !admitted:
					_ = conn.reply(busy(req.ID))
				case !lane.queued[req.Method]:
					_ = conn.reply(call(ctx, h, req))
				case lane.fifo.wait(ctx, conn, turn):
					defer lane.fifo.done()
					_ = conn.reply(call(ctx, h, req))
				}
			})
			continue
		}
		if !done && concurrent[req.Method] {
			inflight.Go(func() {
				// A write failure is recorded on conn and surfaces from the read loop.
				_ = conn.reply(call(ctx, h, req))
			})
			continue
		}
		if !done {
			resp = call(ctx, h, req)
		}
		if resp.JSONRPC == "" {
			continue
		}
		if err := conn.reply(resp); err != nil {
			return err
		}
		// Notifications open only once the hello response is on the wire.
		if ready {
			conn.setReady()
		}
	}
}

// parse validates one frame and answers everything that does not need the
// handler: malformed frames, hello, and calls before hello. done is false
// when req must go to the handler. A zero resp means no reply (a
// notification from the client).
func parse(payload []byte, info HelperInfo, opts optionals, conn *Conn, ready *bool) (req request, resp response, done bool) {
	null := json.RawMessage("null")
	if !json.Valid(payload) {
		return req, failure(null, NewError(CodeParse, nil)), true
	}
	if err := json.Unmarshal(payload, &req); err != nil || req.JSONRPC != "2.0" || req.Method == "" {
		return req, failure(null, NewError(CodeInvalidRequest, nil)), true
	}
	if len(req.ID) == 0 {
		return req, response{}, true
	}
	if !validID(req.ID) {
		return req, failure(null, NewError(CodeInvalidRequest, nil)), true
	}

	if req.Method == "hello" {
		result, rpcErr := hello(req.Params, info, conn)
		if rpcErr != nil {
			return req, failure(req.ID, rpcErr), true
		}
		*ready = true
		return req, response{JSONRPC: "2.0", ID: req.ID, Result: result}, true
	}
	if !*ready {
		return req, failure(req.ID, NewError(CodeNotReady, nil)), true
	}
	if lane := opts.byMethod[req.Method]; lane != nil && !conn.Negotiated(lane.Name) {
		return req, failure(req.ID, NewError(CodeMethodNotFound, nil)), true
	}
	if opts.byMethod[req.Method] != nil {
		if b, err := json.Marshal(req.ID); err != nil || len(b) > MaxOptionalID {
			return req, failure(null, NewError(CodeInvalidRequest, nil)), true
		}
	}
	return req, response{}, false
}

// eofGrace is how long Serve waits, after the client closed its side, for
// concurrent calls that are still running to send their replies.
const eofGrace = 2 * time.Second

func call(ctx context.Context, h Handler, req request) (resp response) {
	hooks := &replyHooks{}
	ctx = context.WithValue(context.WithValue(ctx, callIDKey{}, req.ID), hooksKey{}, hooks)
	defer func() { resp.hooks = hooks }()
	defer func() {
		// One handler's bug answers that call; it must not take the daemon,
		// its pending approvals and every other client down with it.
		if r := recover(); r != nil {
			log.Printf("rpc: %s panicked: %v\n%s", req.Method, r, debug.Stack())
			resp = failure(req.ID, NewError(CodeInternal, nil))
		}
	}()
	result, rpcErr := h.Handle(ctx, req.Method, req.Params)
	if rpcErr != nil {
		return failure(req.ID, rpcErr)
	}
	if result == nil {
		// A nil Result would be dropped by omitempty, leaving neither result nor error.
		result = json.RawMessage("null")
	}
	return response{JSONRPC: "2.0", ID: req.ID, Result: result}
}

func hello(params json.RawMessage, info HelperInfo, conn *Conn) (*helloResult, *Error) {
	var p helloParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, InvalidParams(err.Error())
	}
	if p.Protocol == nil {
		return nil, InvalidParams("protocol is required")
	}
	if *p.Protocol != protocolVersion {
		return nil, NewError(CodeUnsupportedVersion, map[string][]int{"supported": {protocolVersion}})
	}
	caps := negotiate(conn, info, offered(params))
	return &helloResult{
		Protocol:     protocolVersion,
		Helper:       helloHelper{Version: info.Version, OS: info.OS, Arch: info.Arch, Hostname: info.Hostname},
		Capabilities: caps,
	}, nil
}

// validID accepts the JSON string and number ids this protocol uses.
func validID(id json.RawMessage) bool {
	switch c := bytes.TrimSpace(id)[0]; {
	case c == '"', c == '-', c >= '0' && c <= '9':
		return true
	}
	return false
}

func failure(id json.RawMessage, e *Error) response {
	return response{JSONRPC: "2.0", ID: id, Error: e}
}

// encode returns the frame payload for resp, or an internal error in its
// place when the result does not fit in limit or cannot be encoded, so the
// client is never left waiting on an id. The error is measured too: one
// whose id would carry it past limit goes with a null id.
func encode(resp response, limit int) (payload []byte, replaced bool, err error) {
	payload, err = json.Marshal(resp)
	if err == nil && len(payload) <= limit {
		return payload, false, nil
	}
	payload, err = json.Marshal(failure(resp.ID, NewError(CodeInternal, nil)))
	if err == nil && len(payload) <= limit {
		return payload, true, nil
	}
	payload, err = json.Marshal(failure(json.RawMessage("null"), NewError(CodeInternal, nil)))
	return payload, true, err
}
