package claude

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
)

// Claude Code writes the conversation's titles into its file again and
// again, {"type":"ai-title","aiTitle","sessionId"} and
// {"type":"custom-title","customTitle","sessionId"} as in its session
// files; the first comes after the first prompts. The last of each kind
// counts and a custom title wins. A subagent's file or a sidechain record
// names nothing.
func TestTitleRecords(t *testing.T) {
	const sid = "ca4d237e-2b33-48c7-914c-8a8a6f490d08"
	main := "/HOME/.claude/projects/-HOME-proj/" + sid + ".jsonl"
	sub := "/HOME/.claude/projects/-HOME-proj/" + sid + "/subagents/agent-a8b7ce01541ed1304.jsonl"
	m := newTranscript(harness.Env{Cwd: "/HOME/proj"})
	for _, r := range records(t, "transcript-real.jsonl") {
		r.File = main
		m.Map(r)
	}
	if got := engine.ConversationTitle(m.State()); got != "" {
		t.Fatalf("a title before any title record: %q", got)
	}
	rec := func(file, line string) harness.Record {
		return harness.Record{Source: "transcript", File: file, Data: []byte(line)}
	}
	for _, c := range []struct {
		rec  harness.Record
		want string
	}{
		{rec(main, `{"type":"ai-title","aiTitle":"Fix the parser test","sessionId":"`+sid+`"}`), "Fix the parser test"},
		{rec(main, `{"type":"ai-title","aiTitle":"Fix the parser test","sessionId":"`+sid+`"}`), "Fix the parser test"},
		{rec(sub, `{"type":"ai-title","aiTitle":"Explore the parser","sessionId":"`+sid+`"}`), "Fix the parser test"},
		{rec(main, `{"type":"ai-title","aiTitle":"Sidechain","sessionId":"`+sid+`","isSidechain":true}`), "Fix the parser test"},
		{rec(main, `{"type":"ai-title","aiTitle":"Parser and lexer","sessionId":"`+sid+`"}`), "Parser and lexer"},
		{rec(main, `{"type":"custom-title","customTitle":"lexer work","sessionId":"`+sid+`"}`), "lexer work"},
		{rec(main, `{"type":"ai-title","aiTitle":"Lexer only","sessionId":"`+sid+`"}`), "lexer work"},
		{rec(main, `{"type":"custom-title","customTitle":"lexer and tests","sessionId":"`+sid+`"}`), "lexer and tests"},
	} {
		m.Map(c.rec)
		if got := engine.ConversationTitle(m.State()); got != c.want {
			t.Fatalf("after %s: title %q, want %q", c.rec.Data, got, c.want)
		}
	}
}
