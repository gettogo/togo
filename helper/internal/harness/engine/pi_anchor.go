package engine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/procs"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// PromptProcess is the live binding. LaunchFile is supplied only by the
// new-session integration, never by a client or a folder recency guess.
// Birth names the process (procs.Birth); Started, its wall time, stands
// for it only in a proof an earlier helper kept without one.
type PromptProcess struct {
	PID                int
	Started            time.Time
	Birth              string
	Native, LaunchFile string
}

type PiProcess = PromptProcess

func (p PromptProcess) live(ctx context.Context, env harness.Env) bool {
	if p.PID <= 0 || p.Birth == "" && p.Started.IsZero() || env.Procs == nil || !slices.Contains(env.Procs.Tree(ctx), p.PID) {
		return false
	}
	if p.Birth != "" {
		birth, err := processBirth(p.PID)
		return err == nil && birth == p.Birth
	}
	at, err := procs.Started(p.PID)
	return err == nil && at.Equal(p.Started)
}

// identity names the process in the mark of a send. Started is the start
// kept for the process (terminal.Starts), so a retry at the same end after
// an update or a clock change carries the first attempt's identity.
func (p PromptProcess) identity() string {
	return strconv.FormatInt(p.Started.UnixNano(), 10)
}

type piSource struct {
	env                 harness.Env
	path, conv, pattern string
}

func (s *sess) piSource() (piSource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.feeds["session"]
	var file spec.File
	if s.ctx.Err() != nil || !s.gateOK || s.ad == nil || s.ad.origin != "built-in" || s.ad.Adapter.Adapter != "pi" || r == nil ||
		json.Unmarshal([]byte(r.rendered), &file) != nil || !file.Exclusive || file.Glob == "" {
		return piSource{}, source.ErrNoEnd
	}
	return piSource{s.recordsEnvLocked(), r.mapped.path, s.conv, source.Expand(file.Glob, s.env.Vars[source.VarHome])}, nil
}

// PiLaunchEnd checks the same missing-file mark as Write without
// installing a route, starting a session or accepting a process guess.
func (e *Engine) PiLaunchEnd(ctx context.Context, id string, p PromptProcess) error {
	e.mu.Lock()
	s := e.sessions[id]
	e.mu.Unlock()
	if s == nil || p.Native != "" || p.LaunchFile == "" {
		return source.ErrNoEnd
	}
	_, err := s.piAnchor(ctx, p)
	return err
}

func (s *sess) piAnchor(ctx context.Context, p PromptProcess) (source.PromptAnchor, error) {
	return boundedProbe(ctx, func(ctx context.Context) (source.PromptAnchor, error) {
		v, err := s.piSource()
		if err != nil || !p.live(ctx, v.env) || v.conv != p.Native {
			return source.PromptAnchor{}, source.ErrNoEnd
		}
		if v.conv != "" {
			m, err := s.e.SourceEnd(ctx, s.id)
			if err != nil || m.Conversation != p.Native || m.Empty {
				return source.PromptAnchor{}, source.ErrNoEnd
			}
			return source.AnchorPi(v.env, v.path, m)
		}
		if v.path != "" {
			return source.PromptAnchor{}, source.ErrNoEnd
		}
		if p.LaunchFile != "" {
			if ok, _ := filepath.Match(v.pattern, p.LaunchFile); !ok {
				return source.PromptAnchor{}, source.ErrNoEnd
			}
			m, err := new(source.FileHistory).TranscriptEnd(v.env, p.LaunchFile, harness.FileRead{})
			if err != nil || m.MissingAt.IsZero() {
				return source.PromptAnchor{}, source.ErrNoEnd
			}
			m.Feed = "session"
			return source.AnchorPi(v.env, p.LaunchFile, m)
		}
		// No known path. Require positive process attribution after the
		// mark. Two Pis can start in the same folder at the same time.
		paths, err := filepath.Glob(v.pattern)
		if err != nil || len(paths) > source.MaxGlobFiles {
			return source.PromptAnchor{}, source.ErrNoEnd
		}
		if len(paths) > 0 {
			held, err := v.env.Procs.Holders(ctx, paths)
			if err != nil {
				return source.PromptAnchor{}, source.ErrNoEnd
			}
			for _, pids := range held {
				if slices.Contains(pids, p.PID) {
					return source.PromptAnchor{}, source.ErrNoEnd
				}
			}
		}
		now := time.Now().UTC()
		key := sha256.Sum256(fmt.Appendf(nil, "%s/%d/%s", v.env.SessionID, p.PID, p.identity()))
		return source.PromptAnchor{End: source.End{Identity: fmt.Sprintf("process-%x", key), Feed: "session", Empty: true, MissingAt: now}}, nil
	})
}

// Intake performs no terminal I/O. It may run after releasing the pane.
func (t *PromptTarget) Intake(ctx context.Context, p PromptProcess, a source.PromptAnchor, text string) (source.PromptIntake, error) {
	text = t.RecordedText(text)
	return boundedProbe(ctx, func(ctx context.Context) (source.PromptIntake, error) {
		if t.s.claudeCode() {
			return t.claudeIntake(ctx, p, a, text)
		}
		if t.s.openCode2() {
			return t.openCodeIntake(ctx, p, a, text)
		}
		v, err := t.s.piSource()
		if err != nil || !p.live(ctx, v.env) {
			return source.PromptIntake{}, source.ErrPromptPending
		}
		if !t.Current() || p.Native != a.Conversation {
			return source.PromptIntake{}, source.ErrNoEnd
		}
		if p.Native != "" && v.conv == "" {
			return source.PromptIntake{}, source.ErrPromptPending
		}
		if p.Native != "" && p.Native != v.conv {
			return source.PromptIntake{}, source.ErrNoEnd
		}
		path := v.path
		if path == "" && v.conv == "" {
			path = p.LaunchFile
		}
		if path == "" {
			return source.PromptIntake{}, source.ErrPromptPending
		}
		if a.FileKey == "" {
			held, err := v.env.Procs.Holders(ctx, []string{path})
			if err != nil {
				return source.PromptIntake{}, source.ErrPromptPending
			}
			if !slices.Equal(held[path], []int{p.PID}) {
				return source.PromptIntake{}, source.ErrNoEnd
			}
		}
		end, err := new(source.FileHistory).TranscriptEnd(v.env, path, harness.FileRead{})
		if err != nil {
			return source.PromptIntake{}, source.ErrPromptPending
		}
		if !end.MissingAt.IsZero() && !a.MissingAt.IsZero() {
			return source.PromptIntake{}, source.ErrPromptPending
		}
		end.Feed, end.Conversation = "session", v.conv
		if p.Native != "" {
			end, err = t.s.e.SourceEnd(ctx, t.s.id)
			if err != nil {
				return source.PromptIntake{}, source.ErrPromptPending
			}
		}
		got, err := a.Intake(v.env, path, end, text)
		after, check := t.s.piSource()
		// The mapper may discover the very file we just proved while
		// we read it. Any other change of file or chat invalidates it.
		adopted := err == nil && v.conv == "" && after.path == path && after.conv == got.Native
		if check != nil || !p.live(ctx, v.env) {
			return source.PromptIntake{}, source.ErrPromptPending
		}
		if !t.Current() || (!adopted && (after.path != v.path || after.conv != v.conv)) {
			return source.PromptIntake{}, source.ErrNoEnd
		}
		return got, err
	})
}
