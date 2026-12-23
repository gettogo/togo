package engine

import (
	"context"

	"github.com/gettogo/togo/helper/internal/harness"
)

// record maps one record and publishes the result.
func (s *sess) record(ctx context.Context, mapper string, rec harness.Record) {
	if rec.Replay != nil {
		s.restore(ctx, mapper, rec)
		return
	}
	rec.Data = s.e.red.JSON(rec.Data)
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	if s.formatRefusesLocked(rec.Data) {
		return
	}
	if run := s.feeds[rec.Source]; run != nil {
		run.live = true
		if run.stream {
			s.feedReadLocked(run) // an event: the stream is open
		}
	}
	if s.heldForHistoryLocked(rec) {
		return
	}
	s.recordLocked(mapper, rec)
	s.wantHistoryLocked(mapper, rec.Source)
	s.historyChangedLocked()
}

// recordLocked maps one live record (already redacted) and publishes it.
func (s *sess) recordLocked(mapper string, rec harness.Record) {
	s.last[rec.Source] = rec.Data
	m := s.mappers[mapper]
	if m == nil {
		return
	}
	pre, ran := replayMark(m), s.feedWorking
	items, ops := safeMap(m, rec, s.e.cfg.Logf)
	if s.movedLocked() {
		m = s.startOverLocked(mapper)
		if h := s.hookStoreLocked(); h != nil {
			h.remove(false) // the stored chat is the old conversation's
		}
		pre = replayMark(m)
		items, ops = safeMap(m, rec, s.e.cfg.Logf)
		s.movedLocked()
	} else {
		s.followedLocked() // before publishing: the record's items are the new conversation's
	}
	s.mappedLocked(rec)
	s.keepHookLocked(rec, pre, replayMark(m))
	s.liveAt = s.e.cfg.Now()
	s.noteLiveRunLocked(items)
	s.liftMaskLocked(mapper, m, items)
	s.warnPlanLocked(m)
	s.publishMappedLocked(items, ops)
	s.titleChangedLocked()
	if s.needs.hint {
		s.hookFiredLocked()
	}
	s.afterRecordLocked()
	s.followTurnLocked(mapper, rec, ran, items)
	if run := s.feeds[rec.Source]; run != nil {
		run.failures = 0
		s.recoverLocked(run)
	}
}

// warnPlanLocked logs once per session that the mapper met a todo or plan
// call it could not read. It names the adapter and the agent's version and
// nothing the agent wrote.
func (s *sess) warnPlanLocked(m harness.Mapper) {
	w, ok := m.(harness.PlanWatcher)
	if !ok || s.planWarned || !w.PlanUnrecognised() {
		return
	}
	s.planWarned = true
	ver := s.version
	if ver == "" {
		ver = "unknown"
	}
	s.e.cfg.Logf("harness: unrecognised todo format (adapter %s, agent version %s)", s.ad.Adapter.Adapter, ver)
}

func safeMap(m harness.Mapper, rec harness.Record, logf func(string, ...any)) (items []harness.Item, ops []harness.Op) {
	defer func() {
		if r := recover(); r != nil {
			logf("harness: mapper %s panicked on a %s record: %v", m.Name(), rec.Source, r)
			items, ops = nil, nil
		}
	}()
	return m.Map(rec)
}

// afterRecordLocked reacts to state changes: feeds that depend on state,
// the working flag, the queue.
func (s *sess) afterRecordLocked() {
	s.syncFeedsLocked()
	st := s.stateLocked()
	s.followedLocked()
	if t := st["turn"]; t != "" {
		if t != s.turn {
			s.forgetSuggestionLocked() // a new turn brings a new prediction
		}
		s.turn = t
	}
	s.setWorkingLocked(st["working"] == "true")
	s.releaseReadTurnLocked()
	s.refreshStatusLocked()
}
