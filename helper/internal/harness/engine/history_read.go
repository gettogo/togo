package engine

import (
	"context"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// How far a session's history is read, for an observer that records the
// conversation (the workspace). Partial: all of it that is read is
// published, and the agent's own record holds older entries (a replay
// cut at its bound, a past read in pages that stopped). A record made while the agent's past is
// still being read holds only its beginning, and must not pass for all of
// it: the history is loading until every feed has delivered its first
// read, the conversation's past has been read where it is read apart
// (hydrate), and a replay the chat waits for has arrived. A source that
// keeps failing makes it unavailable, with a reason, until it delivers.
//
// A feed whose source names nothing yet (a file not written, a template
// whose path is not known) has nothing to read: it counts as read. What
// it delivers later is new, as when a fresh agent writes its first file.

// The states of a history, as the workspace records them.
const (
	HistoryLoading     = "loading"
	HistoryComplete    = "complete"
	HistoryPartial     = "partial"
	HistoryUnavailable = "unavailable"
)

// Reasons a history cannot be read, in fixed words: they reach clients.
const (
	whyFeedFails   = "the agent's records could not be read"
	whyPastFails   = "the conversation's earlier messages could not be read"
	whyNoFeeds     = "Togo does not read this agent's records"
	whyNotReadHere = "the agent's records are not read here"
)

// readsPast reports whether a feed must say it delivered a first read
// before the history is complete: a file or a database holds the past
// when the feed starts, and an app-server has threads to list and join
// (harness.FirstRead); a stream must have reached the agent. Only feeds
// that hold no past are read when they start: hooks are replayed from the
// hook store first, and a command or a status line tells what happens
// from now.
func readsPast(kind string) bool {
	switch kind {
	case spec.KindHook, spec.KindStatusline, spec.KindStatic, spec.KindCLI:
		return false
	}
	return true
}

// historyLocked says how far the history of the conversation the chat
// shows is read.
func (s *sess) historyLocked() (state, reason string) {
	select {
	case <-s.ready:
	default:
		return HistoryLoading, ""
	}
	if s.ad == nil {
		return HistoryUnavailable, whyNoFeeds
	}
	if !s.gateOK {
		// The version gate or a newer record format: the chat shows the
		// terminal and nothing of the agent's records is read.
		return HistoryUnavailable, whyNotReadHere
	}
	if len(s.ad.feedOrder) == 0 {
		return HistoryUnavailable, whyNoFeeds
	}
	if s.restoring || s.held != nil || s.histGate.waiting != nil {
		// A replay under way, or one the chat waits for: the agent's
		// records read again from their start (a restart, a file cut or
		// replaced) are loading as much as the first time.
		return HistoryLoading, ""
	}
	var vars map[string]string
	for _, name := range s.ad.feedOrder {
		run := s.feeds[name]
		switch {
		case run == nil:
			if vars == nil {
				vars, _ = s.mapperStateLocked()
			}
			if s.feedDueLocked(name, vars) {
				// Its source is known now (a hook replayed at the start
				// named it) and the feed starts on the next sync.
				return HistoryLoading, ""
			}
		case run.readErr != "":
			return HistoryUnavailable, run.readErr
		case !run.read:
			return HistoryLoading, ""
		}
	}
	if ir := s.initialReplay; ir != nil {
		// A replay a version 1 chat waits for (initial_replay.go) is that
		// feed's first read: once the feed said it delivered, or could not
		// (above), the wait says nothing more. Only Open ends the wait, and
		// the workspace never opens the chat.
		if run := s.feeds[ir.feed]; run == nil || !run.read {
			return HistoryLoading, ""
		}
	}
	conv := s.conv
	if conv == "" {
		conv = s.resume
	}
	if conv != "" && s.hydrated != conv && s.wantsPastLocked() {
		if s.histFailed == conv && s.histFails > 0 {
			// Read again on the feed's next record, while retries are left.
			return HistoryUnavailable, whyPastFails
		}
		return HistoryLoading, ""
	}
	if conv != "" && s.hydrated == conv && s.histFailed == conv && s.histFails >= historyRetries {
		return HistoryUnavailable, whyPastFails
	}
	if conv != "" && s.histPartial == conv {
		return HistoryPartial, ""
	}
	for _, run := range s.feeds {
		if run.cutGen == s.convGen+1 {
			return HistoryPartial, ""
		}
	}
	return HistoryComplete, ""
}

// feedDueLocked reports whether a feed not started yet waited for state
// its source needs and has it now, as syncFeedsLocked checks it. One that
// needs no state and did not start cannot be rendered: it never will.
func (s *sess) feedDueLocked(name string, state map[string]string) bool {
	raw, err := rawOf(s.ad.Feeds[name].Kinds)
	if err != nil {
		return false
	}
	refs := stateRef.FindAllStringSubmatch(string(raw), -1)
	if len(refs) == 0 {
		return false
	}
	for _, m := range refs {
		if state[m[1]] == "" {
			return false
		}
	}
	return true
}

// wantsPastLocked reports whether a feed reads its conversation's past
// apart (spec.Feed.History).
func (s *sess) wantsPastLocked() bool {
	for name := range s.feeds {
		if f, ok := s.ad.Feeds[name]; ok && f.History != nil {
			return true
		}
	}
	return false
}

// feedTriedLocked records an attempt to reach run's source that failed
// while the runner goes on trying (harness.ReadFailed): one never reached
// in three tries cannot be read, until it delivers.
func (s *sess) feedTriedLocked(run *feedRun) {
	if s.feeds[run.name] != run || run.read {
		return
	}
	run.tries++
	if run.tries >= 3 && run.readErr == "" {
		run.readErr = whyFeedFails
		s.historyChangedLocked()
	}
}

// feedReadLocked records that run delivered its first read.
func (s *sess) feedReadLocked(run *feedRun) {
	if s.feeds[run.name] != run || (run.read && run.readErr == "") {
		return
	}
	run.read, run.readErr = true, ""
	s.historyChangedLocked()
}

// feedFailedLocked records a failed read of run's source. A source that
// is missing has nothing to read yet; one that failed three times before
// it was ever read cannot be read, until it delivers.
func (s *sess) feedFailedLocked(run *feedRun, missing bool) {
	switch {
	case s.feeds[run.name] != run:
		return
	case missing:
		run.read = true
	case !run.read && run.failures >= 3:
		run.readErr = whyFeedFails
	}
	s.historyChangedLocked()
}

// historyChangedLocked tells the observer how far the history is read
// when that changed since it was last told, in the order of what was
// published: everything read before it has reached the observer already.
func (s *sess) historyChangedLocked() {
	box := s.e.observer.Load()
	if box == nil {
		return
	}
	state, reason := s.historyLocked()
	if state+"\x00"+reason == s.histSaid {
		return
	}
	s.histSaid = state + "\x00" + reason
	adapter, conv, named := "", "", false
	if s.ad != nil {
		st, _ := s.mapperStateLocked()
		adapter, conv, named = s.ad.Adapter.Adapter, st[StateConversation], true
		if conv == "" {
			conv, named = st["harness_session"], false
		}
	}
	box.o.Published(Published{Session: s.id, Run: s.info.Run, Adapter: adapter, Version: s.version,
		Conversation: conv, Named: named, Generation: s.convGen, Restoring: s.restoring, History: state, HistoryReason: reason})
}

// HistoryRead says how far the history of the session's conversation is read;
// ok is false for a session the engine does not serve.
func (e *Engine) HistoryRead(id string) (state, reason string, ok bool) {
	e.mu.Lock()
	s, ok := e.sessions[id]
	e.mu.Unlock()
	if !ok {
		return "", "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, reason = s.historyLocked()
	return state, reason, true
}

// Serving reports whether the engine serves the session already: asking
// it for the session's description then starts nothing.
func (e *Engine) Serving(id string) bool {
	e.mu.Lock()
	s, ok := e.sessions[id]
	e.mu.Unlock()
	return ok && s.begun.Load()
}

// ServeRead serves the session and waits until its history is read, or
// cannot be, or ctx ends: a caller serving many sessions reads a few at a
// time this way.
func (e *Engine) ServeRead(ctx context.Context, id string) {
	if _, err := e.session(ctx, id); err != nil {
		return
	}
	for {
		if state, _, ok := e.HistoryRead(id); !ok || state != HistoryLoading {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}
