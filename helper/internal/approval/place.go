package approval

import (
	"context"
	"slices"
	"strings"

	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
)

// OMP's dialog for a shell command shows neither the folder nor the
// variables its call sets. The agent's record holds the call before the
// dialog is drawn, so a request takes both from the one call it is for. A
// request whose call cannot be told, because none or several fit, says
// that its place is not known, and is only denied.
//
// Set and cleared: the engine names a session's calls whenever they
// change, and none once the agent exits; a session's end forgets them. A
// request kept over a restart keeps its place, taken for one that is not
// the session's own until the engine has read the record again.

// ompShell titles OMP's dialog for a shell command.
const ompShell = "Allow tool: bash"

// ShellCalls takes the shell calls of sessionID that have no result yet,
// and gives the request waiting there the place of its own. A request
// whose place changed is another one: its old id takes no answer.
func (s *Store) ShellCalls(sessionID string, calls []wire.ShellCall) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls[sessionID] = slices.Clone(calls)
	cur := s.pendingForSession(sessionID)
	if cur == nil || !s.placeLocked(&cur.a) {
		return
	}
	before := cur.a.Inspection
	if cur.keying {
		// Keys are on their way: the id stays, and no further key goes
		// into a dialog that is not known to be this request's.
		cur.alike = true
		s.saveLocked()
		return
	}
	s.republishLocked(cur, before)
}

// placeLocked sets where a's command runs, and reports whether that
// changed. Callers hold s.mu.
func (s *Store) placeLocked(a *wire.Approval) bool {
	if a.Agent != "omp" || a.Title != ompShell || a.SessionID == nil {
		return false
	}
	place, elsewhere := wire.Place{PlaceCut: true}, true
	if c, ok := callFor(s.calls[*a.SessionID], a.Command); ok {
		place, elsewhere = inspection.PlaceOf(c), inspection.Elsewhere(c)
	}
	changed := a.Place != place || a.Elsewhere != elsewhere
	a.Place, a.Elsewhere = place, elsewhere
	return changed
}

// callFor is the call command's dialog is for. Where the record says which
// calls wait for an approval, only those count. Two that would run alike
// are as good as one.
func callFor(calls []wire.ShellCall, command string) (wire.ShellCall, bool) {
	asked := slices.ContainsFunc(calls, func(c wire.ShellCall) bool { return c.Approval == wire.CallAsked })
	var found *wire.ShellCall
	for _, c := range calls {
		if c.Approval == wire.CallSettled || asked && c.Approval != wire.CallAsked ||
			command == "" || strings.TrimRight(c.Command, " ") != command {
			continue
		}
		if found != nil && (found.Cwd != c.Cwd || found.Odd != c.Odd || !slices.Equal(found.Env, c.Env)) {
			return wire.ShellCall{}, false
		}
		found = &c
	}
	if found == nil {
		return wire.ShellCall{}, false
	}
	return *found, true
}

type placedKey struct{}

// WithPlaceShown marks an answer from a client that shows where a command
// runs (wire.CapCallPlace).
func WithPlaceShown(ctx context.Context, shown bool) context.Context {
	return context.WithValue(ctx, placedKey{}, shown)
}

func placeShown(ctx context.Context) bool {
	v, _ := ctx.Value(placedKey{}).(bool)
	return v
}
