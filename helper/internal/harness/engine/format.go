package engine

import (
	"encoding/json"
	"fmt"
)

// formatRefusesLocked checks the format version in the records of a
// session whose harness is newer than the adapter was checked against
// (spec.GateFormat); a newer major version is served only on this check.
// It reports whether the records are to be dropped:
// one of them names a format newer than the adapter reads, now or before.
// From then on the session shows the terminal, as one refused at its
// start does.
//
// A record of another type says nothing, so a file read from its tail
// (no header among the records) leaves the session as it was.
func (s *sess) formatRefusesLocked(datas ...json.RawMessage) bool {
	if !s.formatWatch {
		return false
	}
	if !s.gateOK {
		return true
	}
	f := s.ad.Harness.Format
	for _, d := range datas {
		got, ok := formatOf(d, f.Type, f.Field)
		if !ok || got <= float64(f.Max) {
			continue
		}
		// What the adapter held open ends as it does when the agent is
		// gone: nothing will be read to end it later. Running rows end
		// interrupted, open questions stop asking, queued prompts are
		// withdrawn, and the session
		// stops counting as working or as waiting for the user.
		s.agentExitedLocked()
		s.working = false
		if d := s.mission.setWorking(false); d != nil {
			s.missionDeltaLocked(d)
		}
		s.summaryChangedLocked()
		s.formatRefused = true
		s.sum.Store(nil)
		s.gateOK = false
		s.gateWhy = fmt.Sprintf("version %s writes its sessions in a format this adapter does not read (%s %v, read up to %d)", s.version, f.Field, got, f.Max)
		s.e.cfg.Logf("harness: %s: %s; the session shows the terminal", s.ad.Adapter.Adapter, s.gateWhy)
		s.degradeLocked(s.ad.Capabilities)
		return true
	}
	return false
}

// formatOf reads the number in field of a record of the given type. A
// record of that type without a number there says nothing: a newer format
// raises the number, and a file from before the field existed has none.
func formatOf(d json.RawMessage, typ, field string) (float64, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(d, &m) != nil {
		return 0, false
	}
	var t string
	if json.Unmarshal(m["type"], &t) != nil || t != typ {
		return 0, false
	}
	var n float64
	if json.Unmarshal(m[field], &n) != nil {
		return 0, false
	}
	return n, true
}
