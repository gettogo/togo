package engine

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source/httpsrc"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// syncFeedsLocked starts feeds whose templates can now render, and
// restarts a feed whose rendered block changed (a new transcript path).
func (s *sess) syncFeedsLocked() {
	state := s.stateLocked()
	data := s.templateDataLocked(nil)
	records := s.recordsEnvLocked()
	data["cwd"], data["cwd_key"] = records.Vars["cwd"], records.Vars["cwd_key"]
	for _, name := range s.ad.feedOrder {
		f := s.ad.Feeds[name]
		raw, err := rawOf(f.Kinds)
		if err != nil {
			continue
		}
		ready := true
		for _, m := range stateRef.FindAllStringSubmatch(string(raw), -1) {
			if state[m[1]] == "" {
				ready = false
			}
		}
		run := s.feeds[name]
		if !ready {
			continue
		}
		rendered, err := RenderJSON(raw, data)
		if err != nil {
			s.e.cfg.Logf("harness: %s feed %s: %v", s.ad.Adapter.Adapter, name, err)
			continue
		}
		if run != nil && run.rendered == string(rendered) {
			continue
		}
		if run != nil {
			run.cancel()
			s.e.cfg.Logf("harness: %s feed %s restarts: its source changed", s.id, name)
		}
		ctx, cancel := context.WithCancel(s.ctx)
		run = &feedRun{name: name, rendered: string(rendered), cancel: cancel, stream: kindOf(f.Kinds) == spec.KindSSE}
		run.past = readsPast(kindOf(f.Kinds))
		run.read = !run.past
		r := run
		ctx = harness.WithFirstRead(ctx, func() {
			s.mu.Lock()
			s.feedReadLocked(r)
			s.mu.Unlock()
		})
		ctx = harness.WithReadFailed(ctx, func(error) {
			s.mu.Lock()
			s.streamLostLocked()
			s.feedTriedLocked(r)
			s.mu.Unlock()
		})
		if run.stream {
			ctx = httpsrc.WithAnswered(ctx, func(status int) {
				s.mu.Lock()
				r.refused = status != http.StatusOK
				r.opened = r.opened || !r.refused
				if s.feeds[r.name] == r {
					s.streamAnsweredLocked(r)
					if r.opened {
						s.feedReadLocked(r) // the agent is reached
					}
				}
				s.mu.Unlock()
			})
		}
		s.feeds[name] = run
		if f.Hook != nil {
			s.replayHooksLocked(name, f.Mapper)
		}
		go s.runFeed(ctx, run, harness.SourceSpec{Name: name, Kind: kindOf(f.Kinds), Raw: rendered}, f.Mapper)
	}
	s.historyChangedLocked()
}

// runFeed keeps one feed running, retrying with backoff. Missing files are
// waited for; three failures in a row degrade the feed's capabilities.
func (s *sess) runFeed(ctx context.Context, run *feedRun, spec harness.SourceSpec, mapper string) {
	r, ok := harness.LookupRunner(spec.Kind)
	if !ok {
		return
	}
	if f := s.e.cfg.BeforeFeed; f != nil {
		f(ctx, s.id, spec.Name, spec.Kind)
	}
	backoff := time.Second
	for {
		env, emit := s.recordsEnvLocked(), func(rec harness.Record) { s.record(ctx, mapper, rec) }
		var err error
		if ls := s.e.takeLaunchStream(s.id, spec, env); ls != nil {
			err = ls.attach(ctx, emit)
		} else {
			err = r.Watch(ctx, spec, env, emit)
		}
		if ctx.Err() != nil || err == nil {
			return
		}
		missing := isNotExist(err)
		s.mu.Lock()
		if s.feeds[run.name] == run && ctx.Err() == nil {
			s.finishInitialReplayLocked(run.name)
		}
		if !missing {
			run.failures++
			if run.failures == 3 {
				s.e.cfg.Logf("harness: %s feed %s (%s) failed three times: %v", s.ad.Adapter.Adapter, spec.Name, s.ad.Feeds[spec.Name].Stability, err)
				run.down = feedCaps(spec.Kind)
				s.degradeLocked(run.down)
			}
		}
		if ctx.Err() == nil {
			s.feedFailedLocked(run, missing)
		}
		s.mu.Unlock()
		wait := backoff
		if missing {
			wait = time.Second
		} else if backoff < 10*time.Second {
			backoff *= 2
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func isNotExist(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "no such file") || strings.Contains(err.Error(), "does not exist") || strings.Contains(err.Error(), "nothing matches"))
}

// feedCaps are the capabilities a failed feed of a kind takes down.
func feedCaps(kind string) []string {
	switch kind {
	case "statusline":
		return []string{harness.CapStatus, harness.CapUsage, harness.CapContext}
	case "hook":
		return nil
	}
	return []string{harness.CapHistory, harness.CapChatStream}
}

// recoverLocked gives back what a feed's failures took away once it
// delivers again: a feed that failed three times and then recovered would
// otherwise leave the chat off for the life of the session.
func (s *sess) recoverLocked(run *feedRun) {
	changed := false
	for _, c := range run.down {
		if s.degraded[c] {
			delete(s.degraded, c)
			changed = true
		}
	}
	run.down = nil
	if changed {
		s.e.cfg.Logf("harness: %s feed %s delivers again", s.ad.Adapter.Adapter, run.name)
		s.notifyLocked(harness.Notification{Kind: harness.NoteReset, Reason: "adapter"})
	}
}

func (s *sess) degradeLocked(caps []string) {
	changed := false
	for _, c := range caps {
		if harness.Has(s.ad.Capabilities, c) && !s.degraded[c] {
			s.degraded[c] = true
			changed = true
		}
	}
	if changed {
		s.notifyLocked(harness.Notification{Kind: harness.NoteReset, Reason: "adapter"})
	}
}

// stateFeedEvery is how often feeds whose path comes from state are checked
// while no record arrives: an agent can switch its session file while idle
// (omp's /resume writes nothing until the next turn).
var stateFeedEvery = 2 * time.Second

// resyncStateFeeds re-renders state-dependent feeds until the session stops,
// so a session file the agent switched to is followed without a record.
func (s *sess) resyncStateFeeds() {
	if !s.hasStateFeeds() {
		return
	}
	t := time.NewTicker(stateFeedEvery)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		}
		s.mu.Lock()
		if s.gateOK {
			s.syncFeedsLocked()
		}
		s.mu.Unlock()
	}
}

// hasStateFeeds reports whether any feed's block refers to state.
func (s *sess) hasStateFeeds() bool {
	for _, name := range s.ad.feedOrder {
		if raw, err := rawOf(s.ad.Feeds[name].Kinds); err == nil && stateRef.Match(raw) {
			return true
		}
	}
	return false
}
