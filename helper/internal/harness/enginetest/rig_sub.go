package enginetest

import (
	"sync"

	"github.com/gettogo/togo/helper/internal/harness"
)

// Logs are the lines the engine has logged so far.
func (r *Rig) Logs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.logs...)
}

// Sub collects the notifications the engine sends.
type Sub struct {
	mu    sync.Mutex
	notes []harness.Notification
	done  chan struct{}
}

func newSub() *Sub { return &Sub{done: make(chan struct{})} }

func (s *Sub) Notify(n harness.Notification) error {
	s.mu.Lock()
	s.notes = append(s.notes, n)
	s.mu.Unlock()
	return nil
}

func (s *Sub) Done() <-chan struct{} { return s.done }

// Notes returns the notifications so far.
func (s *Sub) Notes() []harness.Notification {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]harness.Notification(nil), s.notes...)
}
