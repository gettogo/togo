package engine

import (
	"fmt"
	"regexp"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
)

// stateLocked merges the mappers' state in feed order: later non-empty
// values win, except working, which harness.MergeWorking decides, ORed
// with the hub's status.
func (s *sess) stateLocked() map[string]string {
	out, states := s.mapperStateLocked()
	working := harness.MergeWorking(states...)
	failed := s.turnFailedLocked(out["turn"], working)
	if failed {
		working = false // the screen ended a turn its hooks never closed
	}
	known := false
	for _, st := range states {
		if _, ok := st["working"]; ok {
			known = true
		}
	}
	now := s.e.cfg.Now()
	if known && s.feedWorking && !working {
		s.feedEndedAt = now
	}
	if known {
		s.turnSeenLocked(out["turn"], s.feedWorking, working)
		s.feedWorking = working
	}
	// The hub follows the pane and settles seconds after the feed saw the
	// turn end; for a while after that end, the feed's word stands.
	feedEnded := known && !working && !s.feedEndedAt.IsZero() && now.Sub(s.feedEndedAt) < feedTrust
	status := s.hubStatus()
	switch {
	case agentGone(status):
		// A crashed or killed agent writes no turn end; its mappers would
		// say working forever.
		working = false
	case status == "working" && !s.holdingStopLocked(states) && !feedEnded && !failed && !s.e.menuKeysJustNow(s.id, now):
		// The hub calls a pane that keeps changing "working". Keys pressed
		// in a list for the phone change it too; that is not the agent.
		working = true
	}
	out["working"] = fmt.Sprint(working)
	out["idle"] = fmt.Sprint(!working)
	return out
}

// turnLocked reports whether the mappers see a turn running, and whether
// any of them reports one at all. Unlike stateLocked it leaves out the
// hub's status, which follows the pane and settles seconds after a turn
// ends.
func (s *sess) turnLocked() (working, known bool) {
	_, states := s.mapperStateLocked()
	for _, st := range states {
		if _, ok := st["working"]; ok {
			known = true
		}
	}
	return harness.MergeWorking(states...), known
}

// mapperStateLocked merges the mappers' state but working, and returns
// each mapper's state for harness.MergeWorking.
func (s *sess) mapperStateLocked() (map[string]string, []map[string]string) {
	out := map[string]string{}
	var states []map[string]string
	seen := map[string]bool{}
	for _, name := range s.ad.feedOrder {
		mname := s.ad.Feeds[name].Mapper
		if seen[mname] {
			continue
		}
		seen[mname] = true
		m := s.mappers[mname]
		if m == nil {
			continue
		}
		st := s.maskedLocked(mname, m.State())
		states = append(states, st)
		for k, v := range st {
			if k == "working" || k == harness.StateWorkingAt {
				continue
			}
			if v != "" {
				out[k] = v
			}
		}
	}
	s.seed.overlay(out)
	return out, states
}

// templateData is what adapter templates see.
func (s *sess) templateDataLocked(args map[string]any) map[string]any {
	data := map[string]any{}
	for k, v := range s.env.Vars {
		data[k] = v
	}
	data["state"] = stateAny(s.stateLocked())
	for k, v := range args {
		if _, taken := data[k]; taken || reservedVars[k] {
			// Phone input never replaces what the helper knows about
			// the session (its folder, endpoint, state).
			continue
		}
		data[k] = v
	}
	return data
}

// reservedVars are template names only the helper sets, even when a
// session has no value for them.
var reservedVars = map[string]bool{
	"home": true, "cwd": true, "cwd_key": true, "session": true, "created": true,
	"port": true, "socket": true, "path": true, "state": true, "endpoint": true, "tty": true,
}

var stateRef = regexp.MustCompile(`\.state\.([A-Za-z0-9_]+)`)

// hubStatus is the hub's status for the session, "" when unknown.
func (s *sess) hubStatus() string {
	if st := s.e.cfg.Status; st != nil {
		return st(s.id)
	}
	return ""
}

// agentGone reports whether a hub status says the agent process exited.
func agentGone(status string) bool {
	return status == wire.StatusEnded || status == wire.StatusFailed || status == "exited"
}
