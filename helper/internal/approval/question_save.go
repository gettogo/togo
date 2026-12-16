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
	restored bool      // only marks read at startup can predate the first session list
	Session  string    `json:"session"`
	Digest   string    `json:"digest"`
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

// ForQuestion binds the key driver to the item the engine read. Recheck
// after waiting for the disk, before reading the pane to choose keys.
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
		s.finishQuestion(m, "")
		return failed
	}
	return nil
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
	m := questionMark{Session: session, Digest: q.digest, Started: s.cfg.Clock()}
	if s.saver != nil {
		if err := s.saveQuestion(ctx, m); err != nil {
			return err
		}
	}
	if q.open != nil && !q.open() {
		s.finishQuestion(m, "")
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
		s.finishQuestion(m, "")
	}
	return err
}
