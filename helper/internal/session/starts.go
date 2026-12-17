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

// begun settles a start begin recorded: confirmed when tmux created it,
// ended when it did not, so its number is never used again. A failed
// first start of a new id is forgotten: the id never comes back.
func (s *Service) begun(id string, n int, err error) {
	switch {
	case s.Starts == nil:
	case err == nil:
		s.Starts.Confirm(id, n)
	case n == 1:
		s.Starts.Forget(id)
	default:
		s.Starts.End(id, n)
	}
}
