package claude

import (
	"encoding/json"
	"strings"

	"github.com/gettogo/togo/helper/internal/harness"
)

// permissionMode takes a permission-mode record: the mode the person set.
func (t *transcript) permissionMode(data json.RawMessage) {
	var pm struct {
		PermissionMode string `json:"permissionMode"`
	}
	if json.Unmarshal(data, &pm) == nil && pm.PermissionMode != "" {
		t.state["mode"] = pm.PermissionMode
	}
}

// titled takes Claude Code's titles of the conversation, written again and
// again through its file, the last of each kind counting: ai-title, the
// one it makes from the work, and custom-title, the one a person gives
// with /rename, which wins. Only the main conversation's file names it; a
// subagent's records are not its title. The conversation's title is the
// state's "title" (engine.ConversationTitle).
func (t *transcript) titled(e entry, rec harness.Record) {
	if e.IsSidechain || (rec.File != "" && conversationOf(rec.File) == "") {
		return
	}
	var r struct {
		AITitle     string `json:"aiTitle"`
		CustomTitle string `json:"customTitle"`
	}
	if json.Unmarshal(rec.Data, &r) != nil {
		return
	}
	if e.Type == "custom-title" {
		t.state["custom_title"] = strings.TrimSpace(r.CustomTitle)
	} else {
		t.state["ai_title"] = strings.TrimSpace(r.AITitle)
	}
	t.state["title"] = t.state["custom_title"]
	if t.state["title"] == "" {
		t.state["title"] = t.state["ai_title"]
	}
}
