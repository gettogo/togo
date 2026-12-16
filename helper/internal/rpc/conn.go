package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"
)

// ErrClosed is returned by Notify once the stream has ended or a write failed.
var ErrClosed = errors.New("rpc: connection closed")

// ErrNotReady is returned by Notify before hello has succeeded, so a client
// never sees a notification ahead of the hello response.
var ErrNotReady = errors.New("rpc: hello not completed")

// Conn is the write side of one served stream. Responses and notifications
// share one mutex so frames from concurrent handlers never interleave.
type Conn struct {
	mu     sync.Mutex
	w      io.Writer
	ready  bool
	closed bool
	err    error

	done      chan struct{}
	closeOnce sync.Once

	// gone is closed when the client has stopped sending (end of stream),
	// before the calls still running are given their moment to reply.
	gone     chan struct{}
	goneOnce sync.Once

	// broken is closed by the first failed write.
	broken     chan struct{}
	brokenOnce sync.Once

	// greeted and negotiated are settled by the first successful hello,
	// under nmu: the read loop asks for them while a write may hold mu.
	nmu        sync.Mutex
	greeted    bool
	negotiated map[string]bool
	// limit, when set, is a frame size the peer asked for below MaxFrame.
	limit int
	// stall, when set, is how long one write may wait for the peer.
	stall time.Duration
}

// ClientGone reports that the connection's client has stopped sending. A
// call still running may finish what cannot be undone, but must not start
// anything on the client's behalf: the client can no longer see or stop it.
func ClientGone(ctx context.Context) bool {
	c := ConnFrom(ctx)
	if c == nil || c.gone == nil {
		return false
	}
	select {
	case <-c.gone:
		return true
	default:
		return false
	}
}

// Gone reports that this connection's client has stopped sending or the
// connection has closed.
func (c *Conn) Gone() bool {
	if c == nil {
		return false
	}
	if c.gone != nil {
		select {
		case <-c.gone:
			return true
		default:
		}
	}
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *Conn) clientGone() {
	if c.gone != nil {
		c.goneOnce.Do(func() { close(c.gone) })
	}
}

type connKey struct{}

func newConn(w io.Writer) *Conn {
	return &Conn{w: w, done: make(chan struct{}), gone: make(chan struct{}), broken: make(chan struct{})}
}

// ConnFrom returns the connection serving the request carried by ctx, or nil
// when ctx did not come from Serve.
func ConnFrom(ctx context.Context) *Conn {
	c, _ := ctx.Value(connKey{}).(*Conn)
	return c
}

func withConn(ctx context.Context, c *Conn) context.Context {
	return context.WithValue(ctx, connKey{}, c)
}

type notification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// Notify writes a JSON-RPC notification. It fails with ErrNotReady before
// hello and ErrClosed after the stream ends.
func (c *Conn) Notify(method string, params any) error {
	payload, err := json.Marshal(notification{JSONRPC: "2.0", Method: method, Params: params})
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	if !c.ready {
		return ErrNotReady
	}
	return c.writeLocked(payload)
}

// Done is closed when the stream has ended.
func (c *Conn) Done() <-chan struct{} {
	return c.done
}

func (c *Conn) setReady() {
	c.mu.Lock()
	c.ready = true
	c.mu.Unlock()
}

func (c *Conn) close() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.closeOnce.Do(func() { close(c.done) })
}

// writeErr reports the first write failure, which ends the stream.
func (c *Conn) writeErr() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// LimitFrames lowers the largest frame this stream writes to n bytes of
// payload. A reply over it becomes an internal error and a notification
// over it fails with ErrFrameTooLarge, so the peer never receives a frame
// it said it cannot take.
func (c *Conn) LimitFrames(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n > 0 && n < MaxFrame {
		c.limit = n
	}
}

func (c *Conn) frameLimit() int {
	if c.limit > 0 {
		return c.limit
	}
	return MaxFrame
}

// SetWriteStall bounds how long one write waits for the peer to read. A
// write that waits longer ends the stream and closes it, so a client that
// stops reading lets go of everything held for it. It reports false, and
// changes nothing, when the stream cannot time out its writes.
func (c *Conn) SetWriteStall(d time.Duration) bool {
	if _, ok := c.w.(interface{ SetWriteDeadline(time.Time) error }); !ok || d <= 0 {
		return false
	}
	c.mu.Lock()
	c.stall = d
	c.mu.Unlock()
	return true
}

// reply writes resp and then runs what its call waited on: told whether
// the reply the handler made is what the client received.
func (c *Conn) reply(resp response) error {
	replaced, err := c.send(resp)
	if resp.hooks != nil {
		for _, fn := range resp.hooks.fns {
			fn(err == nil && !replaced)
		}
	}
	return err
}

func (c *Conn) send(resp response) (replaced bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false, ErrClosed
	}
	if c.err != nil {
		return false, c.err
	}
	// The result is encoded under c.mu, the lock Notify takes. The event hub
	// relies on this: its subscribe result opens the event stream from
	// MarshalJSON, so no event can precede the subscribe response.
	payload, replaced, err := encode(resp, c.frameLimit())
	if err != nil {
		c.err = err
		return replaced, err
	}
	return replaced, c.write(payload)
}

// writeLocked writes one frame. A failed write poisons the conn because the
// peer may have seen a partial frame; an oversized one wrote nothing.
func (c *Conn) writeLocked(payload []byte) error {
	if c.err != nil {
		return ErrClosed
	}
	if len(payload) > c.frameLimit() {
		return ErrFrameTooLarge
	}
	return c.write(payload)
}

func (c *Conn) write(payload []byte) error {
	if c.stall > 0 {
		_ = c.w.(interface{ SetWriteDeadline(time.Time) error }).SetWriteDeadline(time.Now().Add(c.stall))
	}
	err := WriteFrame(c.w, payload)
	if err != nil && !errors.Is(err, ErrFrameTooLarge) {
		c.err = err
		c.brokenOnce.Do(func() { close(c.broken) })
		if closer, ok := c.w.(io.Closer); ok && c.stall > 0 {
			// The read side must end too, or the stream would wait on a
			// client that is no longer heard.
			closer.Close()
		}
	}
	return err
}
