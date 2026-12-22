package wire_test

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A full session update carries both fields at the top level. With neither
// known the wire representation stays compatible with earlier helpers.
func TestSessionProjectWire(t *testing.T) {
	raw, err := os.ReadFile("../../../protocol/v1/fixtures/session.setMute.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Response struct{ Result json.RawMessage }
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	raw = fixture.Response.Result
	var s session.Session
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	want := wire.ProjectMark{Mark: "kite", Tint: "grove"}
	if s.ProjectName != "proj" || s.ProjectMark == nil || *s.ProjectMark != want {
		t.Fatalf("session project: %+v", s.SessionProject)
	}
	fields := func(data []byte) map[string]any {
		t.Helper()
		var result map[string]any
		if err := json.Unmarshal(data, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	check := func(expected map[string]any) {
		t.Helper()
		encoded, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(fields(encoded), expected) {
			t.Fatalf("session encoded as %s, want %+v", encoded, expected)
		}
	}
	expected := fields(raw)
	check(expected)
	s.ProjectMark = nil
	delete(expected, "projectMark")
	check(expected)
	s.ProjectName = ""
	delete(expected, "projectName")
	check(expected)
}
