package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/harness/source/rpc"
	"github.com/gettogo/togo/helper/internal/session"
)

// Stay within the client's harness.open deadline. After this first wait
// the log can be opened even if the source has not replayed.
const initialOpenTimeout = 10 * time.Second

type initialReplay struct {
	feed string
	done chan struct{}
}

// expectInitialReplayLocked recognizes conversations for which we already
// have a source before starting watchers. A new session with no such
// evidence must be able to open an empty chat immediately.
func (s *sess) expectInitialReplayLocked() {
	_, cursor, _ := s.e.log.Since(s.id, 0, 1)
	if cursor != 0 {
		return
	}
	var feed, path string
	switch s.ad.Adapter.Adapter {
	case "omp":
		feed = "session"
		rel := s.stateLocked()["session_rel"]
		if rel != "" && !strings.ContainsAny(rel, "*?[") {
			path = filepath.Join(s.env.Vars["omp_sessions"], rel)
		} else {
			path = source.FollowedFile(s.env)
		}
	case "claude":
		feed = "transcript"
		path = s.stateLocked()["transcript_path"]
	case "codex":
		if s.env.Endpoint != "" && source.LoadFollowed(s.env, rpc.FollowedThread) != "" {
			s.initialReplay = &initialReplay{feed: "appserver", done: make(chan struct{})}
		}
		return
	default:
		return
	}
	if path == "" {
		return
	}
	path, err := source.Confine(path, s.env)
	if err != nil {
		return
	}
	if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
		s.initialReplay = &initialReplay{feed: feed, done: make(chan struct{})}
	}
}

func (s *sess) finishInitialReplayLocked(feed string) {
	if p := s.initialReplay; p != nil && p.feed == feed {
		close(p.done)
		s.initialReplay = nil
		s.historyChangedLocked()
	}
}

func (s *sess) waitInitialOpen(ctx context.Context) error {
	wait, cancel := context.WithTimeout(ctx, initialOpenTimeout)
	defer cancel()
	await := func(done <-chan struct{}) error {
		select {
		case <-done:
			return ctx.Err()
		case <-s.ctx.Done():
			return session.ErrNotFound
		case <-wait.Done():
			if err := ctx.Err(); err != nil {
				return err
			}
			return harness.ErrBusy
		}
	}
	if err := await(s.ready); err != nil {
		return err
	}
	s.mu.Lock()
	replay := s.initialReplay
	s.mu.Unlock()
	if replay == nil {
		return nil
	}
	if err := await(replay.done); err != harness.ErrBusy {
		return err
	}
	// A file may never produce a complete record, or an agent may never
	// rejoin. Release all opens and let a later replay reset the chat.
	s.mu.Lock()
	s.finishInitialReplayLocked(replay.feed)
	s.mu.Unlock()
	return ctx.Err()
}
