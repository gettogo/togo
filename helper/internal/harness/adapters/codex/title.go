package codex

import (
	"encoding/json"
	"strings"

	"github.com/gettogo/togo/helper/internal/harness"
)

func (a *AppServer) parentOf(thread string) string {
	if t := a.threads[thread]; t != nil {
		return t.parent
	}
	return ""
}

// setMain follows the top-level thread the TUI shows. It names the
// conversation: another one (a /new or a /resume at the desk, a resume
// from the phone) makes the engine start the chat over on it with a fresh
// mapper; the same thread again (a helper restart) changes nothing.
func (a *AppServer) setMain(thread string) {
	if thread != a.main {
		// The last thread's name, or its removal, is not this one's.
		delete(a.state, "title")
		delete(a.state, harness.StateTitleGone)
	}
	a.main = thread
	a.state["harness_session"] = thread
	a.state[harness.StateConversation] = thread
	a.remember(thread)
}

// nameMain takes the main thread's name, the conversation's title (state
// "title"). Codex leaves it null until the thread is named; the preview
// beside it is the first prompt in full, which is no title.
func (a *AppServer) nameMain(name *string) {
	if name != nil && strings.TrimSpace(*name) != "" {
		a.state["title"] = strings.TrimSpace(*name)
		delete(a.state, harness.StateTitleGone)
	}
}

// named takes thread/name/updated ({threadId, threadName}): a new name for
// the main thread names the conversation; a subagent's names only its own.
// A null or empty name takes the main thread's name back: said of that
// thread (harness.StateTitleGone), also when this mapper never read it.
func (a *AppServer) named(params json.RawMessage) {
	var p struct {
		ThreadID   string  `json:"threadId"`
		ThreadName *string `json:"threadName"`
	}
	if json.Unmarshal(params, &p) != nil || p.ThreadID == "" || p.ThreadID != a.main {
		return
	}
	if p.ThreadName == nil || strings.TrimSpace(*p.ThreadName) == "" {
		a.state["title"] = ""
		a.state[harness.StateTitleGone] = p.ThreadID
		return
	}
	a.nameMain(p.ThreadName)
}
