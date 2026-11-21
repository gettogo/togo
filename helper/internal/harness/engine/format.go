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
		s.gateOK = false
		s.gateWhy = fmt.Sprintf("version %s writes its sessions in a format this adapter does not read (%s %v, read up to %d)", s.version, f.Field, got, f.Max)
		s.e.cfg.Logf("harness: %s: %s; the session shows the terminal", s.ad.Adapter.Adapter, s.gateWhy)
		s.degradeLocked(s.ad.Capabilities)
		return true
	}
	return false
}

// formatOf reads the number in field of a record of the given type. A
// record of that type without a number there counts as a format unknown
// to every adapter.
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
		return harnessFormatUnknown, true
	}
	return n, true
}

// harnessFormatUnknown stands for a format record with no readable number.
const harnessFormatUnknown = 1 << 30
