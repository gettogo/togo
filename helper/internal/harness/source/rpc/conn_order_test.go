package rpc

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"
)

// slowTransport closes when told to, or fails a write whose response has
// already been handled.
type slowTransport struct {
	*pipe
	closing, proceed chan struct{}
	callback         chan struct{}
}

func (s *slowTransport) Close() error {
	if s.closing != nil {
		close(s.closing)
		<-s.proceed
	}
	return s.pipe.Close()
}
func (s *slowTransport) Write(ctx context.Context, b []byte) error {
	if err := s.pipe.Write(ctx, b); err != nil {
		return err
	}
	if s.callback != nil {
		select {
		case <-s.callback:
			return io.ErrShortWrite
		case <-time.After(time.Second):
			return io.EOF
		}
	}
	return nil
}

// A call cancelled while the connection closes returns at once: no
// response was taken, and the transport may take its time to close.
func TestACancelledCallDoesNotWaitForTheTransportToClose(t *testing.T) {
	a, b := pipes()
	trans := &slowTransport{pipe: a, closing: make(chan struct{}), proceed: make(chan struct{})}
	c := NewConn(trans, Handler{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := c.CallInOrder(ctx, MethodResume, nil, func(json.RawMessage) {}); done <- err }()
	readMsg(t, b)
	go c.Close()
	<-trans.closing
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Error("no result expected")
		}
	case <-time.After(300 * time.Millisecond):
		t.Error("cancel waits behind Close although no response received")
	}
	close(trans.proceed)
	<-c.Done()
}

// A response handled before the write reports an error still answers the
// call: then has run, so the caller must not hear of a failure.
func TestAResponseBeforeAFailedWriteAnswersTheCall(t *testing.T) {
	a, b := pipes()
	trans := &slowTransport{pipe: a, callback: make(chan struct{})}
	c := NewConn(trans, Handler{})
	defer c.Close()
	done := make(chan error, 1)
	go func() {
		_, err := c.CallInOrder(t.Context(), MethodResume, nil, func(json.RawMessage) { close(trans.callback) })
		done <- err
	}()
	msg := readMsg(t, b)
	send(b, `{"id":`+string(msg.ID)+`,"result":{}}`)
	if err := <-done; err != nil {
		t.Errorf("write after callback: %v", err)
	}
}
