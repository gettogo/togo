package store

import (
	"context"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// Admission applies only to the first submission. A replay keeps the
// original receipt even after the terminal disappears. CheckPrompt is a
// pure check of the actual frozen text, before the store clears a draft.
type Admission struct {
	ConversationID, Generation string
	Refuse                     string
	CheckPrompt                func(mode, text string, attachments []string) string
	// RunNative is the run the agent is in now and OpenRequests the native
	// names of what it waits on: a stop for another run has come late.
	RunNative    string
	OpenRequests []string
	// LiveStop means the engine verified the interrupt directly. When
	// the reader lags, the store still knows the active run's identity.
	LiveStop bool
	// HookProofOnly means a transcript cannot recover the submitted
	// field boundaries. Only a direct acknowledgment can prove delivery.
	HookProofOnly bool
}

// Admit returns work only to the call that created it, never to a retry.
// The caller must still claim it before writing to a terminal.
func (s *Store) Admit(ctx context.Context, principal, id string, in Intent, gate Admission) (workspace.Receipt, Work, error) {
	return s.admit(ctx, principal, id, in, &gate)
}
