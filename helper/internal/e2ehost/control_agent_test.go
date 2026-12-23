package e2ehost

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/standin/answers"
)

type listedSession struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Agent string `json:"agent"`
}

func listSessions(t *testing.T, h *Host) []listedSession {
	t.Helper()
	var out []listedSession
	json.Unmarshal(h.api(t, "GET", "/sessions", "")["sessions"], &out)
	return out
}

// GET /sessions is the staged helper's own list: id, name and agent of each.
func TestControlSessionsListsWhatTheHelperHolds(t *testing.T) {
	h, _ := startHostWith(t, buildCommand(t, "togo-standin"))
	if got := listSessions(t, h); got == nil || len(got) != 0 {
		t.Fatalf("a fresh helper lists %v, want an empty list", got)
	}
	var ids []string
	for _, body := range []string{`{"agent":"omp","name":"first one"}`, `{"agent":"opencode","name":"second one"}`, `{"name":"third one"}`} {
		var id string
		json.Unmarshal(h.api(t, "POST", "/session", body)["id"], &id)
		ids = append(ids, id)
	}
	byID := map[string]listedSession{}
	for _, s := range listSessions(t, h) {
		byID[s.ID] = s
	}
	want := []listedSession{{ids[0], "first one", "omp"}, {ids[1], "second one", "opencode"}, {ids[2], "third one", "shell"}}
	if len(byID) != 3 {
		t.Fatalf("listed %v, want %v", byID, want)
	}
	for _, w := range want {
		if byID[w.ID] != w {
			t.Errorf("session %s = %+v, want %+v", w.ID, byID[w.ID], w)
		}
	}
	if status, _ := h.ctlDo(t, "GET", "/sessions", "", "wrong"); status != http.StatusUnauthorized {
		t.Errorf("wrong token = %d", status)
	}
	if status, _ := h.ctlDo(t, "POST", "/sessions", "", h.contract.Control.Token); status != http.StatusMethodNotAllowed {
		t.Errorf("POST /sessions = %d", status)
	}
}

// GET /agent/answers lists what the stand-in recorded for the session, in
// order, and an empty list when it recorded none.
func TestControlAgentAnswers(t *testing.T) {
	h, _ := startHostWith(t, buildCommand(t, "togo-standin"))
	sid := h.newSession(t)
	read := func(session string) []answers.Answer {
		t.Helper()
		var got []answers.Answer
		json.Unmarshal(h.api(t, "GET", "/agent/answers?session="+session, "")["answers"], &got)
		return got
	}
	if got := read(sid); got == nil || len(got) != 0 {
		t.Fatalf("answers before any = %v, want an empty list", got)
	}
	at := time.Date(2026, 11, 22, 1, 2, 3, 0, time.UTC)
	for _, a := range []answers.Answer{
		{At: at, Kind: "permission", Request: "per_1", Prompt: "ls", Answer: "once", Decision: "allow"},
		{At: at, Kind: "question", Request: "frm_1", Prompt: "Which color?", Answer: "Blue"},
	} {
		if err := answers.Record(h.stage.Home, sid, a); err != nil {
			t.Fatal(err)
		}
	}
	got := read(sid)
	if len(got) != 2 || got[0].Decision != "allow" || got[0].Answer != "once" || got[1].Answer != "Blue" || got[1].Decision != "" {
		t.Errorf("answers = %+v", got)
	}
	if other := read("s_aaaaaaaaaa"); len(other) != 0 {
		t.Errorf("another session's answers = %+v", other)
	}
	for _, bad := range []string{"", "-x", "../x", "a/b"} {
		if status, _ := h.ctlDo(t, "GET", "/agent/answers?session="+bad, "", h.contract.Control.Token); status != http.StatusBadRequest {
			t.Errorf("session %q = %d, want 400", bad, status)
		}
	}
	if status, _ := h.ctlDo(t, "GET", "/agent/answers?session="+sid, "", "wrong"); status != http.StatusUnauthorized {
		t.Errorf("wrong token = %d", status)
	}
}

// GET /pane reports inMode 1 while the pane is scrolled back (tmux copy
// mode) and 0 again once it left it, with the pane's text either way.
func TestControlPaneInModeWhileScrolledBack(t *testing.T) {
	h, id := startOMPHost(t)
	c := appConnection(t, h)
	chat(t, c, id)
	// What the pane showed instead is logged when the line never comes.
	pane, found := "", false
	t.Cleanup(func() {
		if t.Failed() && !found {
			t.Logf("the pane last showed:\n%q", pane)
		}
	})
	waitUntil(t, "the stand-in's input line", func() bool {
		pane = paneText(t, h, id)
		found = strings.Contains(pane, "╰─")
		return found
	})
	h.api(t, "POST", "/agent/type", `{"session":"`+id+`","text":"PRINT 120","enter":true}`)
	waitUntil(t, "the printed lines", func() bool { return strings.Contains(paneText(t, h, id), "Printed 120 lines") })

	mode := func() string { return string(h.api(t, "GET", "/pane?session="+id, "")["inMode"]) }
	if got := mode(); got != "0" {
		t.Fatalf("inMode before scrolling back = %s", got)
	}
	tmux := func(args ...string) {
		t.Helper()
		cmd, err := h.run.Tmux(t.Context(), args...)
		if err != nil {
			t.Fatal(err)
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("tmux %v: %v %s", args, err, out)
		}
	}
	tmux("copy-mode", "-t", "="+id+":")
	tmux("send-keys", "-t", "="+id+":", "-X", "page-up")
	waitUntil(t, "inMode 1 in copy mode", func() bool { return mode() == "1" })
	// The text is always the live screen (capture-pane without -M); only
	// inMode tells that the pane is scrolled back.
	if !strings.Contains(paneText(t, h, id), "Printed 120 lines") {
		t.Error("the text is not the live screen while scrolled back")
	}
	tmux("send-keys", "-t", "="+id+":", "-X", "cancel")
	waitUntil(t, "inMode 0 after leaving copy mode", func() bool { return mode() == "0" })
}

func paneText(t *testing.T, h *Host, id string) string {
	t.Helper()
	var text string
	json.Unmarshal(h.api(t, "GET", "/pane?session="+id, "")["text"], &text)
	return text
}
