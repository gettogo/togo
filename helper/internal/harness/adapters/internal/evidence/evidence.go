// Package evidence runs the send-delivery scenarios adapters keep in
// testdata/evidence/: it loads cases.json, feeds each case's material
// through the adapter's mappers, locates the claim mark, counts matching
// intakes after it, reads what became of the approval request an answer
// named, and checks that the outcome the records imply is the outcome
// the case claims - so a wrong example fails and the load, claim, match
// and outcome rules live in one place for all adapters. An adapter
// supplies only its mappers, how to cut a file into records, how to read
// a record's own id, and how to read an answer (nil when it records
// none).
package evidence

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// Case is one row of an adapter's cases.json. Proof names the record
// that proves an outcome; not_taken cases carry no proof at all - the
// record closing their window is sealedBy, which is never acceptance.
type Case struct {
	Name         string          `json:"name"`
	Kind         string          `json:"kind"`
	Outcome      string          `json:"outcome"`
	File         []string        `json:"file"`
	Sent         string          `json:"sent"`
	ClaimAfter   json.RawMessage `json:"claimAfter"`
	Attempts     int             `json:"attempts"`
	Proof        json.RawMessage `json:"proof"`
	RequestID    string          `json:"requestId"`
	Choice       string          `json:"choice"`
	SealedBy     json.RawMessage `json:"sealedBy"`
	Provenance   string          `json:"provenance"`
	AgentVersion string          `json:"agentVersion"`
	Why          string          `json:"why"`
}

// Rec is one record slot of a case file: Raw is the text searched for
// ids; Payloads are what the mapper receives (one event line, or the
// wrapped route messages a feed rebuilds from a single answer).
type Rec struct {
	Raw      string
	Payloads [][]byte
}

// Runner is what one adapter contributes. New returns the mapper for a
// case file; Records cuts that file into record slots; RecordID reports
// a record's own id ("" when it names none); Approval reads what became
// of the request an answer named - closed with the choice the agent
// recorded, or not closed. Adapters that record no approvals leave
// Approval nil.
type Runner struct {
	Dir      string
	New      func(file string) harness.Mapper
	Records  func(m harness.Mapper, file, content string) []Rec
	RecordID func(raw string) string
	Approval func(items map[string]harness.Item, requestID string) (closed bool, recorded string)
}

type feedItem struct {
	it harness.Item
	at int
}

type feed struct {
	raws  []string
	items map[string]feedItem
	// closedAt is the record after which the request the case answers was
	// first closed, or -1.
	closedAt int
}

// Load reads an adapter's cases.json (dir is its testdata/evidence).
func Load(dir string) ([]Case, error) {
	b, err := os.ReadFile(filepath.Join(dir, "cases.json"))
	if err != nil {
		return nil, err
	}
	var cases []Case
	if err := json.Unmarshal(b, &cases); err != nil {
		return nil, err
	}
	for _, c := range cases {
		if c.Name == "" {
			return nil, errors.New("cases.json: a case carries no name")
		}
		switch c.Outcome {
		case "accepted", "ambiguous", "not_taken", "other_choice", "unsupported":
		default:
			return nil, errors.New("cases.json: case " + c.Name + " claims outcome " + c.Outcome)
		}
	}
	return cases, nil
}

// Run checks one case end to end and fails the test when the records
// imply something else than the case claims.
func Run(t *testing.T, r *Runner, c Case) {
	t.Helper()
	if c.Outcome == "unsupported" {
		if len(c.File) != 0 || string(c.Proof) != "null" || string(c.SealedBy) != "null" || c.Kind != "approval" || c.Why == "" {
			t.Fatalf("unsupported placeholder carries material: %+v", c)
		}
		return
	}
	if c.Attempts != 1 && c.Attempts != 2 {
		t.Fatalf("attempts = %d, want 1 or 2", c.Attempts)
	}
	f := run(t, r, c)
	claim := claimIndex(t, r, f, c.ClaimAfter)
	switch c.Kind {
	case "prompt":
		checkPrompt(t, r, f, c, claim)
	case "approval":
		checkApproval(t, r, f, c, claim)
	default:
		t.Fatalf("unknown kind %q", c.Kind)
	}
}

func run(t *testing.T, r *Runner, c Case) *feed {
	t.Helper()
	f := &feed{items: map[string]feedItem{}, closedAt: -1}
	for _, name := range c.File {
		b, err := os.ReadFile(filepath.Join(r.Dir, name))
		if err != nil {
			t.Fatal(err)
		}
		content := string(b)
		m := r.New(name)
		for _, rec := range r.Records(m, name, content) {
			idx := len(f.raws)
			f.raws = append(f.raws, rec.Raw)
			for _, p := range rec.Payloads {
				items, _ := m.Map(harness.Record{At: time.Unix(int64(idx), 0), Data: p})
				for _, it := range items {
					old, seen := f.items[it.ID]
					keep := feedItem{it: it, at: old.at}
					if !seen {
						keep.at = idx
					}
					f.items[it.ID] = keep
				}
			}
			if f.closedAt < 0 && c.Kind == "approval" && r.Approval != nil {
				if closed, _ := r.Approval(f.plain(), c.RequestID); closed {
					f.closedAt = idx
				}
			}
		}
	}
	return f
}

func (f *feed) plain() map[string]harness.Item {
	items := make(map[string]harness.Item, len(f.items))
	for id, x := range f.items {
		items[id] = x.it
	}
	return items
}

// provedBy checks that the record at is the one the case names as proof:
// any later record would otherwise do, and a reader would learn to trust
// the wrong one.
func provedBy(t *testing.T, r *Runner, f *feed, c Case, at int) {
	t.Helper()
	var id string
	if json.Unmarshal(c.Proof, &id) == nil {
		if got := r.RecordID(f.raws[at]); got != id {
			t.Fatalf("the proof names %s, but record %d (%q) carries it", id, at+1, got)
		}
		return
	}
	var n int
	if json.Unmarshal(c.Proof, &n) != nil || n != at+1 {
		t.Fatalf("the proof names %s, but record %d carries it", string(c.Proof), at+1)
	}
}

// claimIndex locates the claim mark: a string is matched against each
// record's own id (first carrier), a number is that record line.
func claimIndex(t *testing.T, r *Runner, f *feed, v json.RawMessage) int {
	t.Helper()
	var id string
	if json.Unmarshal(v, &id) == nil {
		for i, raw := range f.raws {
			if r.RecordID(raw) == id {
				return i
			}
		}
		t.Fatalf("claim mark %s names no record", id)
	}
	var n float64
	if err := json.Unmarshal(v, &n); err != nil {
		t.Fatalf("claim mark %s is neither id nor record line", string(v))
	}
	return line(t, f, int(n), "claim mark")
}

// recordIndex locates a proof or sealedBy record: the LAST record
// carrying its id, which must sit after the claim mark.
func recordIndex(t *testing.T, r *Runner, f *feed, v json.RawMessage, claim int, what string) {
	t.Helper()
	var id string
	if json.Unmarshal(v, &id) == nil {
		last := -1
		for i, raw := range f.raws {
			if r.RecordID(raw) == id {
				last = i
			}
		}
		if last <= claim {
			t.Fatalf("%s %s sits at %d, not after the claim mark %d", what, id, last, claim)
		}
		return
	}
	var n float64
	if err := json.Unmarshal(v, &n); err != nil {
		t.Fatalf("%s %s is neither id nor record line", what, string(v))
	}
	if at := line(t, f, int(n), what); at <= claim {
		t.Fatalf("%s line %d is not after the claim mark %d", what, at, claim)
	}
}

func line(t *testing.T, f *feed, n int, what string) int {
	t.Helper()
	if n < 1 || n > len(f.raws) {
		t.Fatalf("%s line %d outside %d records", what, n, len(f.raws))
	}
	return n - 1
}

// checkPrompt derives the outcome from matching user intakes after the
// claim mark; attempts decide accepted from ambiguous.
func checkPrompt(t *testing.T, r *Runner, f *feed, c Case, claim int) {
	t.Helper()
	if c.RequestID != "" || c.Choice != "" {
		t.Fatal("a prompt case must leave requestId and choice empty")
	}
	matches, at := 0, 0
	for _, x := range f.items {
		if x.it.Kind == harness.KindUser && x.it.User != nil && x.it.User.Text == c.Sent && x.at > claim {
			matches, at = matches+1, x.at
		}
	}
	if matches > 1 {
		t.Fatalf("%d matching intakes after the claim mark; the case shape needs one", matches)
	}
	got := "not_taken"
	if matches == 1 {
		got = "accepted"
		if c.Attempts == 2 {
			got = "ambiguous"
		}
	}
	closing(t, r, f, c, claim)
	if got != c.Outcome {
		t.Fatalf("%d match(es) after the mark with %d attempt(s) means %s, the case claims %s",
			matches, c.Attempts, got, c.Outcome)
	}
	if matches == 1 {
		provedBy(t, r, f, c, at)
	}
}

// checkApproval derives the outcome from what became of the request the
// answer names: closed with a different recorded choice is other_choice
// and never acceptance; closed with our choice is accepted unless two
// attempts share the one record; never closed leaves ambiguity to the
// attempt count.
func checkApproval(t *testing.T, r *Runner, f *feed, c Case, claim int) {
	t.Helper()
	if c.RequestID == "" {
		t.Fatal("an approval case must name the request it answers")
	}
	if r.Approval == nil {
		t.Fatalf("this adapter records no approvals; only the unsupported placeholder may claim one")
	}
	closed, recorded := r.Approval(f.plain(), c.RequestID)
	if closed && f.closedAt <= claim {
		t.Fatalf("request %s closed at record %d, before the claim mark %d: nobody's answer after it can have done that",
			c.RequestID, f.closedAt+1, claim+1)
	}
	var got string
	switch {
	case closed && recorded != c.Choice:
		got = "other_choice"
	case closed:
		got = "accepted"
		if c.Attempts == 2 {
			got = "ambiguous"
		}
	case c.Attempts == 2:
		got = "ambiguous"
	default:
		got = "not_taken"
	}
	closing(t, r, f, c, claim)
	if got != c.Outcome {
		t.Fatalf("request %s closed=%v recorded=%q with %d attempt(s) means %s, the case claims %s",
			c.RequestID, closed, recorded, c.Attempts, got, c.Outcome)
	}
	if closed {
		provedBy(t, r, f, c, f.closedAt)
	}
}

// closing enforces the proof/sealedBy split: not_taken names the record
// that closes the window and carries no proof; every other outcome
// proves with a record after the mark and carries no sealedBy.
func closing(t *testing.T, r *Runner, f *feed, c Case, claim int) {
	t.Helper()
	if c.Outcome == "not_taken" {
		if string(c.Proof) != "null" {
			t.Fatalf("not_taken cannot hold proof: %s (the closing record belongs in sealedBy)", string(c.Proof))
		}
		recordIndex(t, r, f, c.SealedBy, claim, "sealedBy")
		return
	}
	if string(c.SealedBy) != "null" {
		t.Fatalf("%s carries sealedBy %s; only not_taken closes a window", c.Outcome, string(c.SealedBy))
	}
	recordIndex(t, r, f, c.Proof, claim, "proof")
}

// LineRecords cuts a JSON-lines file into one slot per line, where the
// line is its own record payload; the claim and proof ids of such feeds
// are line numbers or the ids the records carry.
func LineRecords(_ harness.Mapper, _, content string) []Rec {
	var out []Rec
	for _, line := range SplitLines(content) {
		out = append(out, Rec{Raw: line, Payloads: [][]byte{[]byte(line)}})
	}
	return out
}

// SSERecords cuts an /api/event capture: each "data:" line is one
// record, without its prefix.
func SSERecords(_ harness.Mapper, _, content string) []Rec {
	var out []Rec
	for _, line := range SplitLines(content) {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		body := strings.TrimPrefix(line, "data: ")
		out = append(out, Rec{Raw: body, Payloads: [][]byte{[]byte(body)}})
	}
	return out
}

// SplitLines drops empty lines and returns the rest.
func SplitLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == '\n' {
			if line := s[start:i]; line != "" {
				out = append(out, line)
			}
			start = i + 1
		}
	}
	return out
}

// FieldID reads one top-level string field of a JSON record ("" when
// absent or not a string).
func FieldID(field, raw string) string {
	var top map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &top) != nil {
		return ""
	}
	var v string
	if json.Unmarshal(top[field], &v) != nil {
		return ""
	}
	return v
}
