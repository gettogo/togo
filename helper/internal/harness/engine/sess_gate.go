package engine

import (
	"context"
	"maps"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
)

// gateRetries are the pauses before asking a version command again after
// it failed to run. A loaded machine or a login PATH still being read can
// fail the first probe; one bad probe would otherwise leave the whole
// session in the terminal.
var gateRetries = []time.Duration{2 * time.Second, 8 * time.Second}

// checkGate runs the version gate, asking again after a transient failure.
func (s *sess) checkGate() gateResult {
	if ep, ok := s.e.endpointFor(s.ctx, s.id); ok && ep.recovered && ep.adapter == s.ad.Adapter.Adapter {
		s.mu.Lock()
		if s.env.Endpoint != ep.url() {
			// Restored only now. A new map: readers that copied s.env keep
			// the old one.
			s.env.Vars = maps.Clone(s.env.Vars)
			s.e.setEndpoint(&s.env, s.id, ep)
		}
		s.mu.Unlock()
		return judgeVersion(ep.version, "", s.ad.Harness.Range)
	}
	for i := 0; ; i++ {
		ctx, cancel := context.WithTimeout(s.ctx, gateTimeout+time.Second)
		r := s.e.gate.check(ctx, s.ad, s.env)
		cancel()
		if !r.transient || i >= len(gateRetries) || s.ctx.Err() != nil {
			return r
		}
		select {
		case <-s.ctx.Done():
			return r
		case <-time.After(gateRetries[i]):
		}
		if s.e.cfg.LoginPath != nil {
			lctx, lcancel := context.WithTimeout(s.ctx, 5*time.Second)
			if p := s.e.cfg.LoginPath(lctx); p != "" {
				// A new map: readers that copied s.env keep the old one.
				s.mu.Lock()
				vars := make(map[string]string, len(s.env.Vars))
				for k, v := range s.env.Vars {
					vars[k] = v
				}
				vars[source.VarPath] = p
				s.env.Vars = vars
				s.mu.Unlock()
			}
			lcancel()
		}
	}
}

func (s *sess) start() {
	defer func() {
		close(s.ready)
		s.mu.Lock()
		s.historyChangedLocked()
		s.mu.Unlock()
	}()
	s.mu.Lock()
	s.historyChangedLocked() // loading, from the start
	s.mu.Unlock()
	r := s.checkGate()
	ahead := !r.ok && r.major && s.ad.Harness.Format != nil
	if ahead {
		r.ok, r.newer, r.reason = true, true, ""
	}
	fence := s.e.loadExitFence(s.id)
	s.mu.Lock()
	s.exit = fence
	s.version, s.gateOK, s.gateWhy = r.version, r.ok, r.reason
	s.untested = r.ok && r.newer
	s.formatWatch = s.untested && s.ad.Harness.Format != nil
	if !r.ok {
		if s.ctx.Err() == nil {
			source.Hooks.Forget(s.id)
		}
		for _, c := range s.ad.Capabilities {
			s.degraded[c] = true
		}
		s.mu.Unlock()
		if r.err != nil {
			s.e.cfg.Logf("harness: %s: %s (%v); the session shows the terminal", s.ad.Adapter.Adapter, r.reason, r.err)
		} else {
			s.e.cfg.Logf("harness: %s: %s; the session shows the terminal", s.ad.Adapter.Adapter, r.reason)
		}
		return
	}
	if r.newer {
		s.e.cfg.Logf("harness: %s: version %s is newer than the adapter was checked against (%s)", s.ad.Adapter.Adapter, r.version, s.ad.Harness.Range)
	}
	for _, name := range s.ad.feedOrder {
		mname := s.ad.Feeds[name].Mapper
		if _, ok := s.mappers[mname]; !ok {
			s.mappers[mname] = s.e.mapperFor(mname, s.mapperEnvLocked())
		}
	}
	if s.hasPaneMoverLocked() {
		go s.watchPane()
	}
	s.storeSummaryLocked()
	s.expectInitialReplayLocked()
	s.syncFeedsLocked()
	s.mu.Unlock()
	go s.seedAtStart()
	go s.resumeHistory()
	go s.resyncStateFeeds()
	if s.e.cfg.OnSummary != nil {
		s.e.cfg.OnSummary(s.id)
	}
	s.e.startBuiltins(s)
	// An exit the hub reported while the session was not yet served has
	// had no event since; one it never saw shows in the pane's process.
	// (No exit notice: the chat told of it when it happened.)
	s.mu.Lock()
	gone := agentGone(s.hubStatus())
	if gone {
		s.goneAt = s.e.cfg.Now()
		s.agentExitedLocked()
		s.setWorkingLocked(s.stateLocked()["working"] == "true")
	}
	at := s.goneAt
	s.mu.Unlock()
	if !gone {
		go s.checkRunStart()
	} else if c, ok := s.e.cfg.Approvals.(exitedApprovals); ok {
		c.AgentExited(s.ctx, s.id, at)
	}
}

func (s *sess) stop() {
	s.cancel()
	s.mu.Lock()
	// OpenCode 2 reoffers pending requests from its own server under
	// fresh ids. Other adapters may rely on the original offer surviving.
	if s.openCode2() {
		for id := range s.needs.asked {
			s.withdrawOfferLocked(id, "")
		}
	}
	for _, q := range s.subs {
		q.close()
	}
	s.subs = map[harness.Subscriber]*subQueue{}
	if s.summaryT != nil {
		s.summaryT.Stop()
	}
	s.mu.Unlock()
}

func (s *sess) waitReady(ctx context.Context) {
	select {
	case <-s.ready:
	case <-ctx.Done():
	case <-time.After(gateTimeout + 2*time.Second):
	}
}

func (s *sess) gateFailed() bool {
	select {
	case <-s.ready:
	default:
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.gateOK
}

func (s *sess) gateReason() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gateWhy
}

func (s *sess) degradedList() []string {
	out := []string{}
	for _, c := range s.ad.Capabilities {
		if s.degraded[c] {
			out = append(out, c)
		}
	}
	return out
}
