package vibe

import (
	"encoding/json"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/internal/evidence"
)

// Evidence cases (testdata/evidence/cases.json) describe how a send that
// left the helper may or may not show up in Vibe's recovery journal -
// the only verified source (the hooks payload is unverified and Togo
// installs none). Journals carry no top-level ids, so claim marks are
// record slots (the journal's native sequence values, pre-converted to
// slot lines here) and proofs and sealing records are entry or callback
// ids, matched against the ids records name themselves by. Approvals
// are native: callback_registered opens a request, callback_resolved
// closes it with the decision, which the mapper answers on the question
// item under the request's own id. A multi-entry projection_delta is
// cut into one slot per entry, each entry proving its own id; the
// mapper still sees the original journal line once.
func TestEvidenceCases(t *testing.T) {
	cases, err := evidence.Load("testdata/evidence")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 7 {
		t.Fatalf("%d cases, want 3 prompt cases and 4 approval cases", len(cases))
	}
	r := &evidence.Runner{
		Dir:     "testdata/evidence",
		New:     func(string) harness.Mapper { return newTestSession(t, t.TempDir()) },
		Records: evidenceJournalRecords,
		RecordID: func(raw string) string {
			var rec struct {
				EntryID    string `json:"entry_id"`
				CallbackID string `json:"callback_id"`
				Routing    struct {
					ID string `json:"id"`
				} `json:"routing"`
				Payload struct {
					CallbackID string `json:"callback_id"`
					Routing    struct {
						ID string `json:"id"`
					} `json:"routing"`
					Delta []struct {
						Entry struct {
							ID string `json:"id"`
						} `json:"entry"`
					} `json:"delta"`
				} `json:"payload"`
			}
			if json.Unmarshal([]byte(raw), &rec) != nil {
				return ""
			}
			if rec.EntryID != "" {
				return rec.EntryID
			}
			p := rec.Payload
			if p.CallbackID != "" {
				return p.CallbackID
			}
			if p.Routing.ID != "" {
				return p.Routing.ID
			}
			if len(p.Delta) == 1 {
				return p.Delta[0].Entry.ID
			}
			return ""
		},
		Approval: func(items map[string]harness.Item, requestID string) (bool, string) {
			return evidence.AnswerOf(t, items, func(id string) bool { return id == requestID })
		},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			evidence.Run(t, r, c)
		})
	}
}

// evidenceJournalRecords cuts a journal into record slots: one per
// entry of a projection_delta, one per other line. Each entry slot
// carries an index naming its own id; only the first slot of a line
// holds the journal text, so the mapper reads the line exactly once.
func evidenceJournalRecords(_ harness.Mapper, _, content string) []evidence.Rec {
	var out []evidence.Rec
	for _, line := range evidence.SplitLines(content) {
		var rec struct {
			Sequence json.RawMessage `json:"sequence"`
			Type     string          `json:"type"`
			Payload  struct {
				Sequence json.RawMessage `json:"sequence"`
				Type     string          `json:"type"`
				Delta    []struct {
					Entry struct {
						ID string `json:"id"`
					} `json:"entry"`
				} `json:"delta"`
			} `json:"payload"`
		}
		if json.Unmarshal([]byte(line), &rec) != nil {
			out = append(out, evidence.Rec{Raw: line, Payloads: [][]byte{[]byte(line)}})
			continue
		}
		d := rec.Payload.Delta
		if len(d) < 2 {
			out = append(out, evidence.Rec{Raw: line, Payloads: [][]byte{[]byte(line)}})
			continue
		}
		seq, typ := rec.Sequence, rec.Type
		if len(seq) == 0 {
			seq, typ = rec.Payload.Sequence, rec.Payload.Type
		}
		for i, e := range d {
			index, err := json.Marshal(struct {
				Sequence json.RawMessage `json:"sequence"`
				Type     string          `json:"type"`
				EntryID  string          `json:"entry_id"`
			}{seq, typ, e.Entry.ID})
			if err != nil {
				panic(err)
			}
			slot := evidence.Rec{Raw: string(index)}
			if i == 0 {
				slot.Payloads = [][]byte{[]byte(line)}
			}
			out = append(out, slot)
		}
	}
	return out
}
