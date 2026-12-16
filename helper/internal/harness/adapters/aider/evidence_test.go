package aider

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/internal/evidence"
)

// Evidence cases (testdata/evidence/cases.json) describe how a send that
// left the helper may or may not show up in the markdown chat history
// aider appends to .aider.chat.history.md. The feed is line-based, so the
// shared runner cuts each file into one record per line (the mapper takes
// a []string of lines); a line carries no native id, so claimAfter, proof
// and sealedBy are record-line offsets. Aider's confirmations are line
// prompts the pane detector answers, but aider echoes each one back into
// the history as a quote line that carries the question and the answer
// together ("> Run shell command? (Y)es/(N)o [Yes]: y"); the mapper folds
// that line into a tool item, so the request and the recorded answer are
// both observable there. There is no native request id, so a case names
// the request by its confirmation question text and Approval reads the
// answer recorded after the last "]: " on that line.
func TestEvidenceCases(t *testing.T) {
	cases, err := evidence.Load("testdata/evidence")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 7 {
		t.Fatalf("%d cases, want 3 prompt cases and 4 approval cases", len(cases))
	}
	r := &evidence.Runner{
		Dir: "testdata/evidence",
		// No created var: every start header qualifies, so the run maps.
		New: func(file string) harness.Mapper {
			return newHistory(harness.Env{Cwd: "/Users/user/proj"})
		},
		Records: evidenceAiderRecords,
		// A history line carries no id; claims are record-line offsets.
		RecordID: func(raw string) string { return "" },
		Approval: evidenceApproval,
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) { evidence.Run(t, r, c) })
	}
}

// evidenceAiderRecords cuts a history file into one record per line,
// keeping blank lines so a record-line offset is the file's line number.
// The mapper unmarshals each record's data as a []string of lines.
func evidenceAiderRecords(_ harness.Mapper, _, content string) []evidence.Rec {
	var out []evidence.Rec
	for _, line := range strings.Split(strings.TrimSuffix(content, "\n"), "\n") {
		payload, err := json.Marshal([]string{line})
		if err != nil {
			panic(err)
		}
		out = append(out, evidence.Rec{Raw: line, Payloads: [][]byte{payload}})
	}
	return out
}

// evidenceApproval reads what became of the request an answer named. The
// request is a confirmation question; the recorded answer is the text
// after the last "]: " on the line that carries the question. A line that
// carries the question but no answer leaves it open (asked, not answered).
func evidenceApproval(items map[string]harness.Item, requestID string) (bool, string) {
	var got string
	n := 0
	for _, x := range items {
		if x.Tool == nil {
			continue
		}
		lines := append([]string{x.Tool.Title}, strings.Split(x.Tool.Output, "\n")...)
		for _, line := range lines {
			if !strings.Contains(line, requestID) {
				continue
			}
			i := strings.LastIndex(line, "]: ")
			if i < 0 {
				continue // the request was asked but no answer was recorded
			}
			n++
			got = strings.TrimSpace(line[i+len("]: "):])
		}
	}
	if n > 1 {
		panic("aider evidence: request " + requestID + " shows " + fmt.Sprint(n) + " recorded answers; the material must carry exactly one")
	}
	if n == 0 {
		return false, ""
	}
	return true, got
}
