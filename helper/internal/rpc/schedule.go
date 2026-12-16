package rpc

import (
	"context"
	"sync"
)

// start assigns turns on the read loop, before goroutine scheduling can
// reorder two calls. A slow client can hold at most one extra busy reply.
func (l *optionalLane) start(ctx context.Context, c *Conn, running *sync.WaitGroup, h Handler, req request) error {
	slots := l.slots
	key := ""
	admitted := true
	if l.Schedule != nil {
		var priority bool
		key, priority = l.Schedule(req.Method, req.Params)
		// Only the read loop takes slots. Other goroutines only free them.
		limit := cap(slots)
		if !priority && limit > 1 {
			limit--
		}
		if len(slots) >= limit {
			slots = l.refusals
			admitted = false
		}
	}
	select {
	case slots <- struct{}{}:
	case <-c.broken:
		return c.writeErr()
	case <-ctx.Done():
		return ctx.Err()
	}
	var turn chan struct{}
	var finish func()
	if admitted {
		if l.queued[req.Method] {
			turn, admitted = l.fifo.take()
		} else if key != "" {
			turn, finish = l.order(key)
		}
	}
	running.Go(func() {
		defer func() { <-slots }()
		switch {
		case !admitted:
			_ = c.reply(busy(req.ID))
		case finish != nil:
			if turn != nil {
				select {
				case <-turn:
				case <-ctx.Done():
				}
				if ctx.Err() != nil {
					finish()
					return
				}
			}
			resp := call(ctx, h, req)
			// The handler has committed. A slow reader must not hold the next send.
			finish()
			_ = c.reply(resp)
		case !l.queued[req.Method]:
			_ = c.reply(call(ctx, h, req))
		case l.fifo.wait(ctx, c, turn):
			defer l.fifo.done()
			_ = c.reply(call(ctx, h, req))
		}
	})
	return nil
}

// Each call waits for its predecessor and publishes its own completion.
// Retain keys only while a handler is running or waiting on that stream.
func (l *optionalLane) order(key string) (chan struct{}, func()) {
	done := make(chan struct{})
	l.mu.Lock()
	if l.tails == nil {
		l.tails = make(map[string]chan struct{})
	}
	prev := l.tails[key]
	l.tails[key] = done
	l.mu.Unlock()
	return prev, func() {
		l.mu.Lock()
		if l.tails[key] == done {
			delete(l.tails, key)
		}
		l.mu.Unlock()
		close(done)
	}
}
