package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// schemaEnums reads the allowed values of each enumerated record field from
// the published schema, keyed like "Receipt.state".
func schemaEnums(t *testing.T) map[string][]string {
	t.Helper()
	_, here, _, _ := runtime.Caller(0)
	path := filepath.Join(filepath.Dir(here), "..", "..", "..", "..", "protocol", "v1", "workspace", "record.schema.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Defs map[string]struct {
			Properties map[string]struct {
				Enum []string `json:"enum"`
			} `json:"properties"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(b, &schema); err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for def, d := range schema.Defs {
		for prop, p := range d.Properties {
			if p.Enum != nil {
				out[def+"."+prop] = p.Enum
			}
		}
	}
	return out
}

// writable lists every value this package can put in an enumerated field,
// either its own constants or the sets it accepts from sources.
var writable = map[string][]string{
	"Receipt.state":             {stateAccepted, stateApplied, stateUncertain, stateWithdrawn, stateRefused, stateSettled},
	"Outcome.decision":          decisions,
	"Receipt.holdReason":        {reasonRequestPending, reasonBusy, reasonDeliveryUnknown, reasonInputUnavailable},
	"Receipt.resolution":        {"arrived", "send_again"},
	"Request.state":             requestStates,
	"Request.responseMode":      responseModes,
	"Message.state":             messageStates,
	"Run.phase":                 runPhases,
	"Conversation.availability": availabilities,
	"Conversation.history":      histories,
	"Conversation.route":        {"terminal", "direct"},
	"ProjectMark.mark":          markNames,
	"ProjectMark.tint":          markNames,
	"Identity.kind":             {kindConversation, kindDraft, kindMessage, kindRun, kindRequest, kindReceipt},
}

func TestEveryValueThePackageCanWriteIsInTheSchema(t *testing.T) {
	enums := schemaEnums(t)
	for field, values := range writable {
		allowed, ok := enums[field]
		if !ok {
			t.Errorf("%s is not enumerated in the schema", field)
			continue
		}
		for _, v := range values {
			if !slices.Contains(allowed, v) {
				t.Errorf("%s: %q is not allowed by the schema", field, v)
			}
		}
	}
	for _, v := range []string{stateQueued, stateWithdrawn, stateUncertain, "complete"} {
		if !slices.Contains(messageStates, v) {
			t.Errorf("message state %q is written but not listed", v)
		}
	}
}

// checkStoredValues runs when each test's store closes: every enumerated
// value actually stored must be one the package declares it can write.
func checkStoredValues(t *testing.T, s *Store) {
	t.Helper()
	columns := map[string]string{
		"Receipt.state":             `SELECT DISTINCT state FROM command`,
		"Receipt.holdReason":        `SELECT DISTINCT hold FROM effect WHERE hold <> ''`,
		"Receipt.resolution":        `SELECT DISTINCT resolution FROM command WHERE resolution <> ''`,
		"Request.state":             `SELECT DISTINCT state FROM request`,
		"Request.responseMode":      `SELECT DISTINCT mode FROM request`,
		"Outcome.decision":          `SELECT DISTINCT decision FROM request WHERE decision <> ''`,
		"Message.state":             `SELECT DISTINCT state FROM message`,
		"Run.phase":                 `SELECT DISTINCT phase FROM run`,
		"Conversation.availability": `SELECT DISTINCT availability FROM conversation`,
		"Conversation.route":        `SELECT DISTINCT route FROM conversation`,
	}
	for field, query := range columns {
		values, err := queryStrings(ctx, s.read, query)
		if err != nil {
			return // the test closed the store or broke the file on purpose
		}
		for _, v := range values {
			if !slices.Contains(writable[field], v) {
				t.Errorf("stored %s %q is not one the package declares", field, v)
			}
		}
	}
}
