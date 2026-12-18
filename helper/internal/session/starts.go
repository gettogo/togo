package session

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// begin records start n of id with the registry before anything of it is
// prepared (starts.Registry.Begin). Without a registry it does nothing.
func (s *Service) begin(id string, n int) error {
	if s.Starts != nil && !s.Starts.Begin(id, n) {
		return fmt.Errorf("session %s: start %d was used already", id, n)
	}
	return nil
}

// begun settles start n of id once tmux was asked to make it, err being
// its answer, and reports whether the session was made and whether that
// is known. A failed call, a timeout among them, may still have made it,
// so tmux is looked at once more: made, the start is confirmed; not made,
// it ends; when that look fails too, it stays open and the next listing
// shows it or ends it (starts.Registry.Failed). Its number is never used
// again either way.
func (s *Service) begun(id string, n int, err error) (made, known bool) {
	made, known = err == nil, err == nil
	if err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		sess, lookErr := s.find(ctx, id)
		cancel()
		switch {
		case lookErr == nil:
			made, known = sess.Run == n, true
		case errors.Is(lookErr, ErrNotFound):
			known = true
		}
	}
	if known && !made {
		s.pi.files.Delete(id) // the Pi file named for it belongs to no start
	}
	switch {
	case s.Starts == nil:
	case made:
		s.Starts.Confirm(id, n)
	case known:
		s.Starts.End(id, n)
	default:
		s.Starts.Failed(id, n)
	}
	return made, known
}
