package approval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
)

// A form need not have a screen approval. Its durable identity comes from
// the agent's question item, never a watcher id or the answer being sent.
type questionMark struct {
	Screen   bool   `json:"screen,omitempty"`
	Claim    string `json:"claim,omitempty"`
	restored bool   // only marks read at startup can predate the first session list
	handoff  bool
	attempt  *byte     // distinguish live calls even when the clock repeats
	Session  string    `json:"session"`
	Digest   string    `json:"digest"`
	Scope    string    `json:"scope,omitempty"` // digest of the HTTP list that can prove absence
	Started  time.Time `json:"started"`
}

type questionKey struct{}
type pinnedQuestion struct {
	digest string
	open   func() bool
}

func digestOf(print string) string {
	sum := sha256.Sum256([]byte(print))
	return hex.EncodeToString(sum[:])
}

// ForQuestion binds the answer to the item the engine read. Recheck
// after waiting for the disk, before choosing keys or sending a reply.
func ForQuestion(ctx context.Context, print string, open func() bool) context.Context {
	return context.WithValue(ctx, questionKey{}, pinnedQuestion{digestOf(print), open})
}

func (s *Store) hasQuestionLocked(session, digest string) bool {
	return slices.ContainsFunc(s.marks, func(m questionMark) bool {
		return m.Session == session && m.Digest == digest
	})
}

// QuestionInDoubt also fences answers by hook after a helper restart.
func (s *Store) QuestionInDoubt(session, print string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.marks) != 0 && s.hasQuestionLocked(session, digestOf(print))
}

// QuestionClosed forgets only the question the agent recorded as closed.
func (s *Store) QuestionClosed(session, print string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.marks) != 0 {
		s.removeMarksLocked(session, digestOf(print), time.Time{})
	}
}

// PruneQuestionMarks drops sessions lost while the helper was down.
// An answer can start in a new session while the watcher lists sessions.
func (s *Store) PruneQuestionMarks(live map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A failed pane read could mean a transient outage. The first
	// successful session list can retire a vanished pane's doubt.
	for _, e := range s.entries {
		if e.restored && e.doubt && e.state == statePending && e.a.SessionID != nil && !live[*e.a.SessionID] {
			s.closeLocked(e, wire.ResolutionGone)
		}
	}
	n := len(s.marks)
	s.marks = slices.DeleteFunc(s.marks, func(m questionMark) bool {
		return m.restored && !live[m.Session]
	})
	if len(s.marks) != n {
		s.saveLocked()
	}
}

func (s *Store) removeMarksLocked(session, digest string, before time.Time) {
	n := len(s.marks)
	s.marks = slices.DeleteFunc(s.marks, func(m questionMark) bool {
		return m.Session == session && (digest == "" || m.Digest == digest) &&
			(before.IsZero() || m.Started.Before(before))
	})
	if len(s.marks) != n {
		s.saveLocked()
	}
}

func (s *Store) saveQuestion(ctx context.Context, m questionMark) error {
	s.mu.Lock()
	if s.hasQuestionLocked(m.Session, m.Digest) {
		s.mu.Unlock()
		return &DoubtError{&AskError{"An earlier answer may have reached this question. Check the terminal"}}
	}
	failed := &AskError{"Could not save the question before answering. Nothing was typed"}
	if m.Scope != "" || m.handoff {
		failed.Msg = "Could not save the question before answering. Nothing was sent"
	}
	if len(s.marks) >= persistMax {
		s.mu.Unlock()
		return failed
	}
	s.marks = append(s.marks, m)
	b, ok := s.keptLocked()
	if !ok || len(b) > persistBytes {
		s.marks = s.marks[:len(s.marks)-1]
		s.mu.Unlock()
		return failed
	}
	ver := s.saver.queue(s.cfg.Path, b)
	s.mu.Unlock()
	if err := s.saver.wait(ctx, ver); err != nil {
		s.releaseQuestion(ctx, m)
		return failed
	}
	return nil
}

// BeginHTTPAnswer persists the attempt before a reply can leave the helper.
// Release the mark on acknowledgement, definite refusal or a failure before sending.
// Otherwise a recorded closure or a pending list after restart settles it.
func (s *Store) BeginHTTPAnswer(ctx context.Context, session, scope string) (func(), error) {
	if scope == "" {
		return nil, &AskError{"Could not identify the question. Nothing was sent"}
	}
	return s.beginReply(ctx, session, digestOf(scope))
}

// BeginHandoff guards a hook or server reply until the agent records it.
// The caller releases only when it knows nothing was handed off.
func (s *Store) BeginHandoff(ctx context.Context, session string) (func(), error) {
	return s.beginReply(ctx, session, "")
}

func (s *Store) beginReply(ctx context.Context, session, scope string) (func(), error) {
	q, ok := ctx.Value(questionKey{}).(pinnedQuestion)
	release := func() {}
	if s.saver != nil {
		if !ok || session == "" {
			return nil, &AskError{"Could not identify the question. Nothing was sent"}
		}
		m := questionMark{Claim: claimOf(ctx).id, Session: session, handoff: true, Scope: scope, Digest: q.digest, Started: s.cfg.Clock(), attempt: new(byte)}
		if err := s.saveQuestion(ctx, m); err != nil {
			return nil, err
		}
		release = func() { s.releaseQuestion(ctx, m) }
	}
	if err := startAnswer(ctx); err != nil {
		release()
		return nil, &AskError{"Could not confirm the answer claim. Nothing was sent"}
	}
	if q.open != nil && !q.open() {
		release()
		return nil, &AskError{"The question changed. Nothing was sent"}
	}
	return release, nil
}

// ReconcileHTTPAnswers consumes one complete list of native question identities.
// A list can prove absence only for its own scope and only for attempts that
// predate this process. A new answer could be racing the read.
func (s *Store) ReconcileHTTPAnswers(session, scope string, pending []string) {
	seen := make(map[string]bool, len(pending))
	for _, print := range pending {
		seen[digestOf(print)] = true
	}
	digest := digestOf(scope)
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.marks)
	s.marks = slices.DeleteFunc(s.marks, func(m questionMark) bool {
		return m.restored && m.Session == session && m.Scope == digest && !seen[m.Digest]
	})
	if len(s.marks) != n {
		s.saveLocked()
	}
}

func (s *Store) releaseQuestion(ctx context.Context, m questionMark) {
	afterReceipt(ctx, func(recorded bool) {
		if recorded {
			s.finishQuestion(m, "")
		}
	})
}

// Remove the mark and close the matching request in the same snapshot.
// The watcher may already have moved on while a form awaited its record.
func (s *Store) finishQuestion(m questionMark, req string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.marks)
	s.marks = slices.DeleteFunc(s.marks, func(saved questionMark) bool { return saved == m })
	if e := s.entries[req]; req != "" && e != nil && e.state == statePending {
		s.closeLocked(e, wire.ResolutionPhone)
	} else if len(s.marks) != n {
		s.saveLocked()
	}
}

// driveQuestion runs under the answer and pane locks. Never clear the
// mark in a defer: an interrupted driver may never report its last key.
func (s *Store) driveQuestion(ctx context.Context, session string, drive func(sent, lost *bool) error) error {
	q, ok := ctx.Value(questionKey{}).(pinnedQuestion)
	if !ok && s.saver != nil {
		return &AskError{"Could not identify the question. Nothing was typed"}
	}
	m := questionMark{Claim: claimOf(ctx).id, Session: session, Digest: q.digest, Started: s.cfg.Clock(), attempt: new(byte)}
	if s.saver != nil {
		if err := s.saveQuestion(ctx, m); err != nil {
			return err
		}
	}
	if err := startAnswer(ctx); err != nil {
		s.releaseQuestion(ctx, m)
		return &AskError{"Could not confirm the answer claim. Nothing was typed"}
	}
	if q.open != nil && !q.open() {
		s.releaseQuestion(ctx, m)
		return &AskError{"The question changed. Nothing was typed"}
	}
	req := s.screenRequestFor(ctx, session)
	var sent, lost bool
	err := drive(&sent, &lost)
	err = doubtAfterKeys(err, sent, lost)
	switch {
	case err == nil:
		s.finishQuestion(m, req)
	case !sent:
		s.releaseQuestion(ctx, m)
	}
	return err
}
