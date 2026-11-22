package session

import (
	"context"
	"errors"
	"fmt"

	"github.com/gettogo/togo/helper/internal/tmux"
)

// AttachCommand returns the argv that attaches a terminal to the session.
// It works for unmanaged sessions too, since attaching changes nothing.
func (s *Service) AttachCommand(ctx context.Context, id string) ([]string, error) {
	sess, err := s.find(ctx, id)
	if err != nil {
		return nil, err
	}
	if sess.Managed {
		return s.Tmux.AttachArgv(sess.ID), nil
	}
	return s.User.AttachArgv(sess.Name), nil
}

// PhoneClientEnv is set in a managed session's environment when the phone
// attaches, so shells and agents started in new panes can tell a phone is
// connected. Panes that already exist keep the environment they started with.
const PhoneClientEnv = "TOGO_CLIENT"

// PhoneAttachment is what the phone needs to attach a terminal to a session.
type PhoneAttachment struct {
	// Argv is the command to run on the host.
	Argv []string
	// ScrollbackExit, when not empty, is the byte sequence the phone writes
	// right before the user's input after it scrolled back. It is empty for
	// the user's own sessions, whose tmux server togo does not configure,
	// and when the togo server lacks the key or one of its bindings.
	ScrollbackExit string
}

// PhoneAttach is AttachCommand for the phone. A tmux attach command cannot
// carry an environment into the session's panes, so for a managed session
// it first sets TOGO_CLIENT=1 in the session environment. The user's own
// sessions are attached to unchanged.
func (s *Service) PhoneAttach(ctx context.Context, id string) (PhoneAttachment, error) {
	sess, err := s.find(ctx, id)
	if err != nil {
		return PhoneAttachment{}, err
	}
	if !sess.Managed {
		return PhoneAttachment{Argv: s.User.AttachArgv(sess.Name)}, nil
	}
	if err := s.Tmux.SetEnvironment(ctx, sess.ID, PhoneClientEnv, "1"); err != nil {
		if errors.Is(err, tmux.ErrNoSession) {
			return PhoneAttachment{}, fmt.Errorf("%w: %s", ErrNotFound, id)
		}
		return PhoneAttachment{}, fmt.Errorf("tmux set-environment: %w", err)
	}
	return PhoneAttachment{Argv: s.Tmux.AttachArgv(sess.ID), ScrollbackExit: s.scrollbackExit(ctx)}, nil
}

// PhoneAttachCommand returns only the argv of PhoneAttach.
func (s *Service) PhoneAttachCommand(ctx context.Context, id string) ([]string, error) {
	a, err := s.PhoneAttach(ctx, id)
	return a.Argv, err
}
