package opencode

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
)

// recordedPermission is the permission of the 1.x recording, for a folder
// outside the project.
func recordedPermission(t *testing.T) (props map[string]any) {
	t.Helper()
	raw, err := os.ReadFile("testdata/events.sse")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(raw), "\n") {
		var ev struct {
			Type       string
			Properties map[string]any
		}
		if json.Unmarshal([]byte(strings.TrimPrefix(l, "data: ")), &ev) == nil && ev.Type == "permission.asked" {
			return ev.Properties
		}
	}
	t.Fatal("no permission is recorded")
	return nil
}

func inspected(t *testing.T, props map[string]any) *wire.Inspection {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"type": "permission.asked", "properties": props})
	if err != nil {
		t.Fatal(err)
	}
	m := NewEvents(harness.Env{})
	m.setMain(props["sessionID"].(string))
	items, _ := m.Map(harness.Record{Data: raw})
	if len(items) == 0 || items[0].Question == nil {
		t.Fatal("no question")
	}
	return items[0].Question.Inspection
}

// A permission that runs no command shows all it covers, so it can be
// allowed; only one too long for that is cut.
func TestAPermissionShowsAllItCovers(t *testing.T) {
	const recorded = "permission: external_directory\npattern: /etc/*\nfilepath: /etc/hosts\nparentDir: /etc"
	if i := inspected(t, recordedPermission(t)); i == nil || i.Text != recorded || i.Kind != wire.SubjectText ||
		i.Source != wire.SourceHook || !inspection.MayAnswer(i, false) {
		t.Fatalf("the recorded permission: %+v", i)
	}
	long := strings.Repeat("a", wire.MaxInspectionBytes)
	for name, tc := range map[string]struct {
		change map[string]any
		text   string // "" is only checked for being cut
		whole  bool
	}{
		"every pattern": {map[string]any{"permission": "read", "patterns": []string{"a.go", "b.go", "*"}, "metadata": map[string]any{}},
			"permission: read\npattern: a.go\npattern: b.go\npattern: *", true},
		"a page": {map[string]any{"permission": "webfetch", "patterns": []string{"https://a.dev/x?y=1"}, "metadata": map[string]any{"url": "https://a.dev/x?y=1", "timeout": 30, "format": nil}},
			"permission: webfetch\npattern: https://a.dev/x?y=1\ntimeout: 30\nurl: https://a.dev/x?y=1", true},
		"an edit with its change": {map[string]any{"permission": "edit", "patterns": []string{"a.go"}, "metadata": map[string]any{"filepath": "/w/a.go", "diff": "-a\n+" + long, "files": []any{1}}},
			"permission: edit\npattern: a.go\nfilepath: /w/a.go\nalso carries: diff, files", true},
		"a pattern of two lines": {map[string]any{"permission": "read", "patterns": []string{"a\nfilepath: b"}, "metadata": nil},
			"permission: read\npattern: \"a\\nfilepath: b\"", true},
		"no pattern":         {map[string]any{"permission": "doom_loop", "patterns": []string{}, "metadata": nil}, "permission: doom_loop", true},
		"a pattern too long": {map[string]any{"patterns": []string{"/etc/*", long}}, "", false},
		"a path too long":    {map[string]any{"metadata": map[string]any{"filepath": long}}, "", false},
		"too many patterns":  {map[string]any{"patterns": strings.Split(strings.Repeat("/etc/*,", 2000), ",")}, "", false},
	} {
		props := recordedPermission(t)
		for k, v := range tc.change {
			props[k] = v
		}
		i := inspected(t, props)
		if i == nil || inspection.MayAnswer(i, false) != tc.whole || tc.text != "" && i.Text != tc.text || (i.OmittedBytes > 0) == tc.whole || i.OmittedUnknown {
			t.Errorf("%s: %+v", name, i)
		}
	}
	nameless := recordedPermission(t)
	delete(nameless, "permission")
	if i := inspected(t, nameless); i != nil {
		t.Errorf("a permission without a kind: %+v", i)
	}
}

// OpenCode 2.x names the same things; its recorded request is for a shell.
func TestAPermissionShowsAllItCovers2(t *testing.T) {
	recs := recorded2(t)
	at := indexOf(t, recs, "permission.asked", "7C4NfP4bD3rgmwKGOjO35KqdloGPUsVV")
	var event event2
	var d ev2
	if json.Unmarshal(recs[at].Data, &event) != nil || json.Unmarshal(event.Data, &d) != nil {
		t.Fatal("no permission is recorded")
	}
	ask := func(resources ...string) *wire.Inspection {
		m := NewEvents2(harness.Env{SessionID: "s_oc2", Cwd: "/tmp/work"})
		run(m, recs[:at])
		d := d
		d.Action, d.Resources = "edit", resources
		items, _ := m.permission2(d, recs[at].At)
		return items[0].Question.Inspection
	}
	if i := ask("a.go", "b.go"); i == nil || i.Text != "permission: edit\npattern: a.go\npattern: b.go" || !inspection.MayAnswer(i, false) {
		t.Errorf("%+v", i)
	}
	if i := ask("a.go", strings.Repeat("b", wire.MaxInspectionBytes)); i == nil || inspection.MayAnswer(i, false) {
		t.Errorf("too long: %+v", i)
	}
}

// A call that runs several commands asks for each: all of them are shown,
// and they do not pass for one command.
func TestAShellPermissionShowsEveryCommand(t *testing.T) {
	m := NewEvents(harness.Env{})
	m.setMain("s")
	send := func(raw string) []harness.Item {
		items, _ := m.Map(harness.Record{Data: json.RawMessage(raw)})
		return items
	}
	send(`{"type":"message.part.updated","properties":{"part":{"sessionID":"s","messageID":"m","id":"p","callID":"c","type":"tool","tool":"bash","state":{"status":"running","input":{"command":"printf first && printf second > output.txt"}}}}}`)
	ask := func(patterns ...string) *wire.Inspection {
		b, _ := json.Marshal(patterns)
		return send(`{"type":"permission.asked","properties":{"id":"per","sessionID":"s","permission":"bash","patterns":` + string(b) + `,"always":["printf *"],"metadata":{},"tool":{"messageID":"m","callID":"c"}}}`)[0].Question.Inspection
	}
	if i := ask("printf first", "printf second"); i == nil || i.Text != "permission: bash\ncommand: printf first && printf second > output.txt\npattern: printf first\npattern: printf second\nalways: printf *" || i.Kind != wire.SubjectText || !inspection.MayAnswer(i, false) {
		t.Errorf("%+v", i)
	}
	if i := ask("make", strings.Repeat("x", wire.MaxInspectionBytes)); i == nil || i.OmittedBytes == 0 || inspection.MayAnswer(i, false) {
		t.Errorf("too long: %+v", i)
	}
	recs := recorded2(t)
	at := indexOf(t, recs, "permission.asked", "7C4NfP4bD3rgmwKGOjO35KqdloGPUsVV")
	var event event2
	var d ev2
	if json.Unmarshal(recs[at].Data, &event) != nil || json.Unmarshal(event.Data, &d) != nil {
		t.Fatal("no permission is recorded")
	}
	m2 := NewEvents2(harness.Env{SessionID: "s_oc2", Cwd: "/tmp/work"})
	run(m2, recs[:at])
	d.Resources = append(d.Resources, "echo again")
	items, _ := m2.permission2(d, recs[at].At)
	if i := items[0].Question.Inspection; i == nil || i.Text != "permission: shell\ncommand: echo hi > a.txt\npattern: echo hi > a.txt\npattern: echo again\nalways: echo *" {
		t.Errorf("2.x: %+v", i)
	}
}

func TestMissingPermissionTargetsMayOnlyBeDenied(t *testing.T) {
	for _, path := range []any{"a\nb", "a\rb", "a\u200bb", []string{"a", "b"}} {
		props := recordedPermission(t)
		props["metadata"] = map[string]any{"filepath": path}
		i := inspected(t, props)
		if i == nil || !i.OmittedUnknown || inspection.MayAnswer(i, false) || !inspection.MayAnswer(i, true) {
			t.Errorf("incomplete target: %+v", i)
		}
	}
}

func TestSeveralPatternsCannotStandInForAMissingCommand(t *testing.T) {
	var calls shellCalls
	for _, command := range []string{"", strings.Repeat("x", wire.MaxInspectionBytes+1), "make"} {
		raw, _ := json.Marshal(map[string]string{"command": command})
		calls.remember("c", "s", "m", "bash", raw)
		if command == "make" {
			// A copy that is no longer the command of this call.
			call := calls["c"]
			call.command = "other"
			calls["c"] = call
		}
		if i := calls.inspection("c", "s", "m", "bash", []string{"first", "second"}, nil, nil); i != nil {
			t.Fatal("allowed patterns without a verified command")
		}
	}
}
