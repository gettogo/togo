package workspace

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/wire"
)

func TestInspectionSurvivesWorkspaceRecord(t *testing.T) {
	head := "  echo\t你好\n\u202e\x1b\r\n"
	text := head + strings.Repeat(" ", wire.MaxInspectionBytes-len(head))
	for _, a := range []Action{
		{Kind: "question", SubjectKind: "command", Command: text, Target: "shop", Source: "hook"},
		{Kind: "question", SubjectKind: "text", Target: text, Source: "hook", OmittedBytes: 20, Redacted: true},
		// A newer helper's subject kind still reads, as an unproven summary.
		{Kind: "question", SubjectKind: "patch", Target: text, Command: "run", Source: "hook"},
		{Kind: "command", Command: text, Target: "shop", Source: "hook"},
		{Kind: "file", Target: text, Source: "hook", OmittedBytes: 5, Redacted: true},
		{Kind: "url", Target: text, Source: "screen"},
		{Kind: "text", Target: text, Source: "hook"},
		{Kind: "command", Command: text, Target: "shop", Source: "dialog"},
		{Kind: "text", Target: text, Source: "missing"},
		{Kind: "command", Command: "legacy", Target: "shop"},
	} {
		u := Request{Identity: Identity{"request", "r", "2"}, ConversationID: "c", Generation: "g", RunID: "run",
			Question: "Allow?", Action: a, State: "open", ResponseMode: "terminal", Choices: []Choice{{ID: "1", Label: "Yes"}}}
		b, err := json.Marshal(Items{&u})
		if err != nil {
			t.Fatal(err)
		}
		var got Items
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		if r, ok := got[0].(*Request); !ok || r.Action != a {
			t.Fatalf("lost %s text or metadata", a.Kind)
		}
	}
}

func TestMalformedInspectionInvalidatesTheRequest(t *testing.T) {
	const command = `"kind":"command","target":"shop","command":"run",`
	over := strings.Repeat("é", wire.MaxInspectionBytes/2) + "x"
	for name, action := range map[string]string{
		"missing command":           `"kind":"question","subjectKind":"command","target":"shop","source":"hook"`,
		"unexpected command":        `"kind":"question","subjectKind":"text","target":"shop","source":"hook","command":"run"`,
		"empty subject":             `"kind":"question","subjectKind":"","target":"shop","source":"hook"`,
		"long unknown subject":      `"kind":"question","subjectKind":"patch","target":"` + over + `","source":"hook"`,
		"wrong route":               command + `"subjectKind":"command","source":"hook"`,
		"unknown provenance":        `"kind":"question","subjectKind":"file","target":"shop"`,
		"null":                      command + `"source":null`,
		"unknown":                   command + `"source":"guess"`,
		"missing source":            command + `"redacted":true`,
		"missing source for length": command + `"omittedBytes":1`,
		"negative":                  command + `"source":"hook","omittedBytes":-1`,
		"null count":                command + `"source":"hook","omittedBytes":null`,
		"null flag":                 command + `"source":"screen","redacted":null`,
		"long command":              `"kind":"command","target":"shop","command":"` + over + `","source":"hook"`,
		"long file":                 `"kind":"file","target":"` + over + `","source":"hook"`,
		"ambiguous":                 `"kind":"file","target":"shop","command":"run","source":"hook"`,
		"question":                  `"kind":"question","target":"shop","source":"hook"`,
	} {
		t.Run(name, func(t *testing.T) {
			data := `[{"kind":"request","id":"r","rev":"2","conversationId":"c","generation":"g","runId":"run",
				"question":"Allow?","choices":[{"id":"1","label":"Yes"}],"state":"open","responseMode":"live",
				"action":{` + action + `}}]`
			var items Items
			if err := json.Unmarshal([]byte(data), &items); err != nil {
				t.Fatal(err)
			}
			if _, ok := items[0].(*Unreadable); !ok {
				t.Fatal("bad inspection retained a usable choice")
			}
		})
	}
}
