package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
)

// Transport moves whole JSON-RPC messages.
type Transport interface {
	Read(ctx context.Context) ([]byte, error)
	Write(ctx context.Context, msg []byte) error
	Close() error
}

// Handler receives what the other side sends on its own. Both functions
// run on the read loop and must not block.
type Handler struct {
	Notification func(Message)
	Request      func(Message)
	// answered runs, in tests, when a call's response was received and
	// before the caller sees it: what the caller does with the result then
	// comes late, as it may on a busy machine.
	answered func(method string)
}

// ErrClosed is returned for calls on a closed connection.
var ErrClosed = errors.New("rpc: connection closed")

// Conn is one JSON-RPC connection.
type Conn struct {
	t       Transport
	h       Handler
	next    atomic.Int64
	writeMu sync.Mutex

	mu      sync.Mutex
	pending map[string]chan *Message
	// then holds what runs on the read loop with a call's result, before
	// anything the other side sent after that result is handled.
	then map[string]func(json.RawMessage)
	err  error
	done chan struct{}
	once sync.Once
}

// NewConn starts reading t. The connection ends when t fails or Close is
// called.
func NewConn(t Transport, h Handler) *Conn {
	c := unstartedConn(t, h)
	go c.readLoop()
	return c
}

// unstartedConn lets a feed bind its callbacks to the connection itself
// before any incoming message can reach them.
func unstartedConn(t Transport, h Handler) *Conn {
	return &Conn{t: t, h: h, pending: map[string]chan *Message{}, then: map[string]func(json.RawMessage){}, done: make(chan struct{})}
}

// Done is closed when the connection ended.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Err says why the connection ended.
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Close ends the connection; pending calls fail with ErrClosed.
func (c *Conn) Close() error {
	c.finish(ErrClosed)
	return nil
}

func (c *Conn) finish(err error) {
	c.once.Do(func() {
		c.mu.Lock()
		c.err = err
		pending := c.pending
		c.pending, c.then = map[string]chan *Message{}, map[string]func(json.RawMessage){}
		c.mu.Unlock()
		// Calls learn of the end first: a transport may take its time to
		// close, and no response comes for them any more.
		for _, ch := range pending {
			close(ch)
		}
		_ = c.t.Close()
		close(c.done)
	})
}

func (c *Conn) readLoop() {
	ctx := context.Background()
	for {
		b, err := c.t.Read(ctx)
		if err != nil {
			c.finish(err)
			return
		}
		var m Message
		if json.Unmarshal(b, &m) != nil {
			continue // a malformed message is dropped, not fatal
		}
		switch {
		case m.IsResponse():
			c.mu.Lock()
			ch, ok := c.pending[idKey(m.ID)]
			then := c.then[idKey(m.ID)]
			delete(c.pending, idKey(m.ID))
			delete(c.then, idKey(m.ID))
			c.mu.Unlock()
			if ok && then != nil && m.Error == nil {
				then(resultOf(&m))
			}
			if ok {
				ch <- &m
			}
		case m.IsRequest():
			if c.h.Request != nil {
				c.h.Request(m)
			}
		case m.IsNotification():
			if c.h.Notification != nil {
				c.h.Notification(m)
			}
		}
	}
}

type answerWriteKey struct{}

type answerWrite struct {
	begin   func() error
	writing func()
}

// BeforeAnswerWrite lets Runner.Answer save an attempt once the reply is
// ready and the writer is held. A refusal from begin prevents the write.
// Only writing signals that a transport error may mean a lost reply.
func BeforeAnswerWrite(ctx context.Context, begin func() error, writing func()) context.Context {
	return context.WithValue(ctx, answerWriteKey{}, answerWrite{begin: begin, writing: writing})
}

func (c *Conn) write(ctx context.Context, m Message) error {
	return c.writeIf(ctx, m, nil)
}

func (c *Conn) writeIf(ctx context.Context, m Message, current func() bool) error {
	m.JSONRPC = "2.0"
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	select {
	case <-c.done:
		return ErrClosed
	default:
	}
	// Only Runner.Answer binds a write to a particular live request.
	if current != nil {
		if err := c.prepareAnswer(ctx, current); err != nil {
			return err
		}
	}
	return c.t.Write(ctx, b)
}

func (c *Conn) prepareAnswer(ctx context.Context, current func() bool) error {
	if !current() {
		return ErrNoRequest
	}
	a, ok := ctx.Value(answerWriteKey{}).(answerWrite)
	if !ok {
		return nil
	}
	if a.begin != nil {
		if err := a.begin(); err != nil {
			return err
		}
		// The reader can resolve or replace the request during the save.
		if !current() {
			return ErrNoRequest
		}
	}
	select {
	case <-c.done:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	if a.writing != nil {
		a.writing()
	}
	return nil
}

// Call sends a request and waits for its response or ctx.
func (c *Conn) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return c.call(ctx, method, params, nil)
}

// CallInOrder is Call, and runs then with a successful result on the read
// loop, before anything the other side sent after its response is handled:
// a server request or notification that follows the result in the stream
// is never handled ahead of it. then must not block for long. Once then has
// run, the call returns its result, even when ctx ended meanwhile.
func (c *Conn) CallInOrder(ctx context.Context, method string, params any, then func(json.RawMessage)) (json.RawMessage, error) {
	return c.call(ctx, method, params, then)
}

func (c *Conn) call(ctx context.Context, method string, params any, then func(json.RawMessage)) (json.RawMessage, error) {
	raw, err := marshalParams(params)
	if err != nil {
		return nil, err
	}
	id := numID(c.next.Add(1))
	ch := make(chan *Message, 1)
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return nil, ErrClosed
	}
	c.pending[idKey(id)] = ch
	if then != nil {
		c.then[idKey(id)] = then
	}
	c.mu.Unlock()
	// drop forgets the call; false when the read loop has already taken its
	// response, which then arrives on ch.
	drop := func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		_, waiting := c.pending[idKey(id)]
		delete(c.pending, idKey(id))
		delete(c.then, idKey(id))
		return waiting
	}
	var m *Message
	var ok bool
	err = c.write(ctx, Message{ID: id, Method: method, Params: raw})
	if err == nil {
		select {
		case m, ok = <-ch:
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	if err != nil {
		if drop() || then == nil {
			return nil, err
		}
		// Its response was taken and is being handled in order: the call
		// did answer, and what then did with it stands.
		m, ok = <-ch
	}
	if !ok {
		return nil, ErrClosed
	}
	if m.Error != nil {
		return nil, m.Error
	}
	if c.h.answered != nil {
		c.h.answered(method)
	}
	return resultOf(m), nil
}

// resultOf is a successful response's result, null when it carries none.
func resultOf(m *Message) json.RawMessage {
	if len(m.Result) == 0 {
		return json.RawMessage("null")
	}
	return m.Result
}

// Notify sends a notification.
func (c *Conn) Notify(ctx context.Context, method string, params any) error {
	raw, err := marshalParams(params)
	if err != nil {
		return err
	}
	return c.write(ctx, Message{Method: method, Params: raw})
}

// Reply answers a server request with a result or an error.
func (c *Conn) Reply(ctx context.Context, id json.RawMessage, result json.RawMessage, rpcErr *Error) error {
	return c.replyIf(ctx, id, result, rpcErr, nil)
}

func (c *Conn) replyIf(ctx context.Context, id, result json.RawMessage, rpcErr *Error, current func() bool) error {
	m := Message{ID: id}
	if rpcErr != nil {
		m.Error = rpcErr
	} else {
		if len(result) == 0 {
			result = json.RawMessage("null")
		}
		m.Result = result
	}
	return c.writeIf(ctx, m, current)
}

func marshalParams(params any) (json.RawMessage, error) {
	switch p := params.(type) {
	case nil:
		return nil, nil
	case json.RawMessage:
		return p, nil
	}
	b, err := json.Marshal(params)
	return b, err
}
