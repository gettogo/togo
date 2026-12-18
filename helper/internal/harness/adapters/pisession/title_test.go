package pisession

import (
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
)

// Pi's session name is the conversation's title (testdata/session.jsonl
// names it); an empty name clears it, as Pi's getSessionName reads it:
// the title is taken back, for the session the header names. Another
// session starts knowing nothing.
func TestSessionNameAndItsRemoval(t *testing.T) {
	m := New("pi.session", harness.Env{Cwd: "/Users/user/proj"})
	all := lines(t)
	replay(t, m, all)
	st := m.State()
	if engine.ConversationTitle(st) != "Parser fix" || st[harness.StateTitleGone] != "" {
		t.Fatalf("recorded: title %q, gone %q", engine.ConversationTitle(st), st[harness.StateTitleGone])
	}
	id := st["harness_session"]
	replay(t, m, []string{`{"type":"session_info","id":"a00000f1","parentId":"a0000010","timestamp":"2026-11-06T14:05:00.000Z","name":"  "}`})
	if st := m.State(); engine.ConversationTitle(st) != "" || st[harness.StateTitleGone] != id {
		t.Fatalf("after an empty name: title %q, gone %q, want gone %q", engine.ConversationTitle(st), st[harness.StateTitleGone], id)
	}
	other := strings.Replace(all[0], id, "b0000001", 1)
	replay(t, m, []string{other})
	if st := m.State(); engine.ConversationTitle(st) != "" || st[harness.StateTitleGone] != "" {
		t.Fatalf("another session: title %q, gone %q", engine.ConversationTitle(st), st[harness.StateTitleGone])
	}
}
