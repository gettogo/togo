package session

import (
	"context"
	"errors"
)

// prepareRun makes the run of an agent Togo starts in session id: its
// endpoint, an optional integration, and for a fresh Pi the file it is to
// write (newPiFile).
func (s *Service) prepareRun(ctx context.Context, id, agent, dir string, launch Launch) Launch {
	s.pi.files.Delete(id)
	run, path := s.newPiFile(agent, dir, s.integrate(ctx, id, agent, launch.WithEndpoint(agent, id, dir)))
	if path != "" {
		s.pi.files.Store(id, path)
	}
	return run
}

func (s *Service) integrate(ctx context.Context, id, agent string, run Launch) Launch {
	if s.PrepareLaunch == nil {
		return run
	}
	next, err := s.PrepareLaunch(ctx, id, agent, run)
	if err == nil && next.Program != run.Program {
		err = errors.New("integration changed the session program")
	}
	if err == nil {
		err = validateArgs(next.Args)
	}
	if err != nil {
		if s.Logf != nil {
			s.Logf("session %s: optional launch integration unavailable: %v", id, err)
		}
		return run
	}
	return next
}
