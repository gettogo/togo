package session

import "fmt"

// begin records start n of id with the registry before anything of it is
// prepared (starts.Registry.Begin). Without a registry it does nothing.
func (s *Service) begin(id string, n int) error {
	if s.Starts != nil && !s.Starts.Begin(id, n) {
		return fmt.Errorf("session %s: start %d was used already", id, n)
	}
	return nil
}

// begun settles a start begin recorded: confirmed when tmux created it.
// A failed call, a timeout among them, may still have made the session,
// so the start is not ended here: the next listing shows it or ends it
// (starts.Registry.Failed). Its number is never used again either way.
func (s *Service) begun(id string, n int, err error) {
	switch {
	case s.Starts == nil:
	case err == nil:
		s.Starts.Confirm(id, n)
	default:
		s.Starts.Failed(id, n)
	}
}
