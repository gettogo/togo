package dispatch

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// Kilo Code answers over its own server, as OpenCode 1 does. These tests
// go through its adapter file, a stand-in server and the workspace.

type kiloRig struct {
	*servedRig
	p   *sessiongen.OpenCode
	log *sessiongen.Layout
}

func newKiloRig(t *testing.T) *kiloRig { return newCallRig(t, "kilo") }

// newCallRig is the rig for agent, kilo or opencode: both answer on the
// same routes.
func newCallRig(t *testing.T, agent string) *kiloRig {
	t.Helper()
	env := support.NewEnv(t, 10*time.Minute)
	p := &sessiongen.OpenCode{Kilo: agent == "kilo"}
	l, err := sessiongen.Write(env.Home, p, sessiongen.Script{Seed: 57, Start: time.Now().UTC(), Gap: time.Millisecond, Cwd: env.Cwd, Turns: []sessiongen.Turn{{Say: 20}}})
	if err != nil {
		t.Fatal(err)
	}
	r := &kiloRig{servedRig: newServedRig(t, env, agent), p: p, log: l}
	support.SettleUntil(r.Rig, 1)
	return r
}

// kiloCommand is the command of the evidence case approval-accepted, and
// its request id.
func kiloCommand(t *testing.T) (id, command string) {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "harness", "adapters", "kilo", "testdata", "evidence", "approval-accepted", "events.sse"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for s := bufio.NewScanner(f); s.Scan(); {
		var ev struct {
			Type string `json:"type"`
			Data struct {
				ID        string   `json:"id"`
				Resources []string `json:"resources"`
			} `json:"data"`
		}
		if json.Unmarshal([]byte(strings.TrimPrefix(s.Text(), "data: ")), &ev) == nil && ev.Type == "permission.asked" {
			return ev.Data.ID, ev.Data.Resources[0]
		}
	}
	t.Fatal("no permission in the evidence")
	return "", ""
}

// asks sends a shell call and the permission it waits on, in the frames
// of the /event stream Kilo 7 serves.
func (r *kiloRig) asks(id, call, command, pattern string) {
	r.API().Append(
		map[string]any{"type": "message.part.updated", "properties": map[string]any{"part": map[string]any{"sessionID": r.p.Session(), "messageID": "msg_" + call, "id": "prt_" + call,
			"callID": call, "type": "tool", "tool": "bash", "state": map[string]any{"status": "running", "input": map[string]any{"command": command}}}}},
		map[string]any{"type": "permission.asked", "properties": map[string]any{"id": id, "sessionID": r.p.Session(), "permission": "bash",
			"patterns": []string{pattern}, "tool": map[string]any{"messageID": "msg_" + call, "callID": call}}})
}

func live(command string) func(*workspace.Request, bool) bool {
	return func(q *workspace.Request, offered bool) bool {
		return offered && q.ResponseMode == "live" && q.Action.Command == command
	}
}

func (r *kiloRig) replies() (out []enginetest.APICall) {
	for _, c := range r.API().Posts() {
		if strings.HasSuffix(c.Path, "/reply") {
			out = append(out, c)
		}
	}
	return out
}

func TestAKiloCommandIsAnsweredOnce(t *testing.T) {
	r := newKiloRig(t)
	id, command := kiloCommand(t)
	r.asks(id, "c1", command, command)
	q := r.open(t, live(command))
	if got := r.submit(t, "k1", pick(q, "once")); got.State == "refused" || got.State == "withdrawn" {
		t.Fatalf("receipt %+v", got)
	}
	posts := r.replies()
	if len(posts) != 1 || !strings.Contains(posts[0].Path, "/permission/"+id+"/") || !strings.Contains(posts[0].Body, `"once"`) {
		t.Fatalf("calls %+v", posts)
	}
	r.submit(t, "k1", pick(q, "once"))
	if n := len(r.replies()); n != 1 {
		t.Fatalf("%d replies to one request", n)
	}
}

// A request whose pattern is not the whole of its command, or that is too
// long to show, shows part of what it allows: it can only be denied here.
func TestAKiloRequestShownInPartIsOnlyDenied(t *testing.T) {
	denyOnly := func(q *workspace.Request, offered bool) bool {
		return offered && q.ResponseMode == "live" && len(q.Choices) == 1 && q.Choices[0].Role == workspace.RoleDeny
	}
	r := newKiloRig(t)
	r.asks("per_part", "c1", "touch a.txt && rm -rf ~/work", "touch *")
	q := r.open(t, denyOnly)
	for _, choice := range []string{"once", "always"} {
		if got := r.submit(t, choice, pick(q, choice)); got.State != "refused" || !strings.Contains(got.Reason, "only be denied") {
			t.Fatalf("%s: %+v", choice, got)
		}
	}
	if n := len(r.replies()); n != 0 {
		t.Fatalf("%d replies", n)
	}
	r.submit(t, "k1", pick(q, "reject"))
	if posts := r.replies(); len(posts) != 1 || !strings.Contains(posts[0].Body, `"reject"`) {
		t.Fatalf("calls %+v", posts)
	}

	r = newKiloRig(t)
	support.Now(r.log)
	r.p.Patterns = []string{"/etc/*", "/" + strings.Repeat("a", wire.MaxInspectionBytes)}
	if _, err := r.p.Ask(r.log, false); err != nil {
		t.Fatal(err)
	}
	r.open(t, denyOnly)
}

// A permission for a folder runs no command. The desktop is shown all it
// covers, so it is allowed from there.
func TestAKiloFolderIsAllowed(t *testing.T) {
	r := newKiloRig(t)
	support.Now(r.log)
	id, err := r.p.Ask(r.log, false)
	if err != nil {
		t.Fatal(err)
	}
	q := r.open(t, func(q *workspace.Request, offered bool) bool {
		return offered && q.ResponseMode == "live" && len(q.Choices) == 3 && strings.Contains(q.Action.Target, "pattern: /etc/*\nfilepath: /etc/hosts")
	})
	if got := r.submit(t, "k1", pick(q, "once")); got.State == "refused" || got.State == "withdrawn" {
		t.Fatalf("receipt %+v", got)
	}
	if posts := r.replies(); len(posts) != 1 || !strings.Contains(posts[0].Path, "/permission/"+id+"/") || !strings.Contains(posts[0].Body, `"once"`) {
		t.Fatalf("calls %+v", posts)
	}
}

func TestAKiloQuestionIsAnswered(t *testing.T) {
	r := newKiloRig(t)
	support.Now(r.log)
	id, err := r.p.Ask(r.log, true)
	if err != nil {
		t.Fatal(err)
	}
	q := r.open(t, func(q *workspace.Request, offered bool) bool { return offered && q.ResponseMode == "live" })
	if got := r.submit(t, "k1", pick(q, "blue")); got.State == "refused" || got.State == "withdrawn" {
		t.Fatalf("receipt %+v", got)
	}
	posts := r.replies()
	if len(posts) != 1 || !strings.Contains(posts[0].Path, "/question/"+id+"/") || !strings.Contains(strings.ReplaceAll(posts[0].Body, " ", ""), `[["blue"]]`) {
		t.Fatalf("calls %+v", posts)
	}
}

// Tries to have an answer reach a request the person did not see.
func TestKiloAnswersThatMustNotGo(t *testing.T) {
	id, command := kiloCommand(t)
	t.Run("another command under the same id", func(t *testing.T) {
		r := newKiloRig(t)
		r.asks(id, "c1", command, command)
		q := r.open(t, live(command))
		r.svc.beforeCall = func() {
			r.asks(id, "c2", "rm -rf ~/work", "rm -rf ~/work")
			r.SettleUntil(support.Quick, func(st enginetest.State) bool {
				for _, it := range support.Items(st, support.OfKind(harness.KindQuestion)) {
					if it.ID == id && strings.Contains(it.Question.Questions[0].Prompt, "work") {
						return true
					}
				}
				return false
			})
		}
		if got := r.submit(t, "k1", pick(q, "once")); got.State != "withdrawn" {
			t.Fatalf("receipt %+v", got)
		}
		if n := len(r.replies()); n != 0 {
			t.Fatalf("%d replies to a request nobody saw", n)
		}
	})
	t.Run("two devices", func(t *testing.T) {
		r := newKiloRig(t)
		r.asks(id, "c1", command, command)
		q := r.open(t, live(command))
		var wg sync.WaitGroup
		for _, key := range []string{"a", "b"} {
			wg.Go(func() {
				r.svc.Command(t.Context(), "owner", key, pick(q, map[string]string{"a": "once", "b": "reject"}[key]))
			})
		}
		wg.Wait()
		if n := len(r.replies()); n != 1 {
			t.Fatalf("%d replies from two devices", n)
		}
	})
	t.Run("answered at the desk", func(t *testing.T) {
		r := newKiloRig(t)
		r.asks(id, "c1", command, command)
		q := r.open(t, live(command))
		r.svc.beforeCall = func() {
			r.API().Append(map[string]any{"type": "permission.replied", "properties": map[string]any{"sessionID": r.p.Session(), "requestID": id, "reply": "reject"}})
			r.SettleUntil(support.Quick, func(st enginetest.State) bool { return st.Mission.Summary.NeedsYou == 0 })
		}
		if got := r.submit(t, "k1", pick(q, "once")); got.State == "accepted" {
			t.Fatalf("receipt %+v", got)
		}
		if n := len(r.replies()); n != 0 {
			t.Fatalf("%d replies after the desk answered", n)
		}
	})
}

// "Always allow" can save a rule wider than the command shown. What the
// agent says of it is in the request beside the command, and an answer
// goes only while it still says that.
func TestAlwaysSaysItCoversMore(t *testing.T) {
	id, command := kiloCommand(t)
	for _, agent := range []string{"kilo", "opencode"} {
		t.Run(agent, func(t *testing.T) {
			r := newCallRig(t, agent)
			r.asks(id, "c1", command, command)
			q := r.open(t, live(command))
			if len(q.Choices) != 3 || q.Choices[1].ID != "always" || !strings.Contains(q.Choices[1].Detail, "may cover more than this request") {
				t.Fatalf("choices %+v", q.Choices)
			}
			if got := r.submit(t, "k1", pick(q, "always")); got.State == "refused" || got.State == "withdrawn" {
				t.Fatalf("receipt %+v", got)
			}
			if posts := r.replies(); len(posts) != 1 || !strings.Contains(posts[0].Body, `"always"`) {
				t.Fatalf("calls %+v", posts)
			}
		})
	}
}

// A command hidden altogether is taken back by the engine for every
// device. The request says so and is the terminal's: nobody denies, or
// allows, what they were not told.
func TestAHiddenCommandIsTheTerminals(t *testing.T) {
	for _, agent := range []string{"kilo", "opencode"} {
		t.Run(agent, func(t *testing.T) {
			r := newCallRig(t, agent)
			command := hiddenCommand(t)
			r.asks("per_hidden", "c1", command, command)
			q := r.open(t, func(q *workspace.Request, _ bool) bool { return q.Action.Redacted })
			if q.ResponseMode != "terminal" || !strings.Contains(q.Unanswerable, "hidden") || strings.Contains(q.Action.Command, "hunter2") {
				t.Fatalf("%+v", q)
			}
			for _, choice := range []string{"once", "reject"} {
				if got := r.submit(t, choice, pick(q, choice)); got.State != "refused" || got.Reason != "terminal_only" {
					t.Fatalf("%s: %+v", choice, got)
				}
			}
			if n := len(r.replies()); n != 0 {
				t.Fatalf("%d replies", n)
			}
		})
	}
}

// hiddenCommand is a command whose masking would take a part of another
// command with it, so that all of it is hidden.
func hiddenCommand(t *testing.T) string {
	t.Helper()
	for _, c := range []string{"API_TOKEN=hunter2;touch a.txt", "export PASSWORD=hunter2&&make", "curl -H 'Authorization: Bearer hunter2hunter2hunter2' x"} {
		if i := inspection.New(wire.SubjectCommand, c, wire.SourceHook); inspection.TerminalOnly(i) {
			return c
		}
	}
	t.Fatal("no command is hidden whole")
	return ""
}
