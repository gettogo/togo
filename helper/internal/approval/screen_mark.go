package approval

import (
	"context"
	"slices"
	"strconv"

	"github.com/gettogo/togo/helper/internal/wire"
)

// A redacted dialog cannot be restored by id: even its fingerprint or
// option labels can disclose what the inspection left out. Remember only
// its keyed identity. A watcher may rediscover it before its hook does.
func (s *Store) saveScreen(ctx context.Context, e *entry, session, fp string, create bool) error {
	digest, err := screenDigest(s.cfg.Path, session, fp, create)
	if err != nil {
		return err
	}
	m := questionMark{Session: session, Digest: digest, Screen: true, Claim: claimOf(ctx).id,
		Started: s.cfg.Clock(), attempt: new(byte)}
	if err := s.saveQuestion(ctx, m); err != nil {
		return err
	}
	s.mu.Lock()
	e.screen = true
	s.mu.Unlock()
	return nil
}

// matchScreenLocked runs before announcing a new or newly drawn dialog.
// A missing key cannot prove that this is a different prompt.
func (s *Store) matchScreenLocked(e *entry) {
	if e.fingerprint == "" || e.a.SessionID == nil || e.a.Source == wire.SourceAsk {
		return
	}
	session := *e.a.SessionID
	for _, m := range s.marks {
		if !m.Screen || m.Session != session {
			continue
		}
		digest, err := screenDigest(s.cfg.Path, session, screenIdentity(e), false)
		if err != nil || digest == m.Digest {
			e.screen, e.doubt, e.claim = true, true, m.Claim
		} else {
			s.clearScreenLocked(session)
		}
		return
	}
}

// Callers save or publish the resulting snapshot while still holding s.mu.
func (s *Store) clearScreenLocked(session string) bool {
	n := len(s.marks)
	s.marks = slices.DeleteFunc(s.marks, func(m questionMark) bool {
		return m.Screen && m.Session == session
	})
	return n != len(s.marks)
}

// Spaces omitted from a fingerprint can change the command. Use the
// same drawing the typist checks before a key, never the cursor position.
func screenIdentity(e *entry) string {
	if e.fingerprint == "" {
		return ""
	}
	return strconv.Quote(e.fingerprint) + e.drawn
}

// A new key would turn every existing comparison into a false mismatch.
func (s *Store) canCreateKeyLocked() bool {
	return !slices.ContainsFunc(s.marks, func(m questionMark) bool { return m.Screen })
}

// A late hook can reveal that an uncertain dialog we kept is sensitive.
// Replace its saved approval with a keyed mark in the same snapshot.
func (s *Store) hideDoubtLocked(e *entry) {
	if s.saver == nil || !e.doubt || e.screen || e.a.Inspection == nil || !e.a.Inspection.Redacted || e.a.SessionID == nil || len(s.marks) >= persistMax {
		return
	}
	session := *e.a.SessionID
	digest, err := screenDigest(s.cfg.Path, session, screenIdentity(e), s.canCreateKeyLocked())
	if err != nil {
		return
	}
	s.marks = append(s.marks, questionMark{Session: session, Screen: true, Claim: e.claim, Digest: digest, Started: e.a.CreatedAt})
	e.screen = true
}
