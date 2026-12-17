package terminal

import (
	"cmp"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
)

// titleCases are recordings with and without a title of the agent's own:
// OMP's title record and Pi's session name, and the agents whose adapters
// read none. want is the main conversation's title, the session having
// its default name.
var titleCases = []struct {
	agentCase
	main, want string
}{
	{agentCase{"omp", "omp", "/Users/dev/project", func(t testing.TB, s string) []engine.Published {
		return mapped(t, s, "omp.session", harness.Env{Cwd: "/Users/dev/project"},
			lines(t, adapterData("omp", "testdata", "session.jsonl"), "session", ""))
	}}, "0b7c1f2a9e", "Fix the parser test"},
	{agentCase{"omp-untitled", "omp", "/Users/dev/project", func(t testing.TB, s string) []engine.Published {
		return mapped(t, s, "omp.session", harness.Env{Cwd: "/Users/dev/project"},
			lines(t, adapterData("omp", "testdata", "session-19.jsonl"), "session", ""))
	}}, "", ""},
	{agentCase{"pi-untitled", "pi", "/Users/user/proj", func(t testing.TB, s string) []engine.Published {
		return mapped(t, s, "pi.session", harness.Env{Cwd: "/Users/user/proj"},
			lines(t, adapterData("pisession", "testdata", "fork-parent.jsonl"), "session", ""))
	}}, "", ""},
}

// wantTitle is what a conversation of the batches should be called when
// the session has the default name: the agent's last title, else the
// subject of its first prompt, else that name.
func wantTitle(batches []engine.Published, conv, name string) string {
	agent, subject := "", ""
	for _, p := range batches {
		if p.Conversation != conv {
			continue
		}
		if t := cleanTitle(p.Title); t != "" {
			agent = t
		}
		for _, it := range p.Items {
			if u := it.User; subject == "" && it.Kind == harness.KindUser && u != nil && it.Parent == "" && !u.Queued && !u.Withdrawn {
				subject = subjectOf(u.Text)
			}
		}
	}
	return cmp.Or(agent, subject, name)
}

func TestRecordedTitles(t *testing.T) {
	type tc = struct {
		agentCase
		main, want string
	}
	all := append([]tc{}, titleCases...)
	for _, a := range agentCases {
		all = append(all, tc{a, "", ""})
	}
	pinned := map[string]string{"pi": "Parser fix", "opencode1": "togo spike", "opencode2": "Reply ok", "codex": "Check example.com response"}
	for _, c := range all {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, t.TempDir(), Options{Page: 7})
			defer r.close()
			r.session("s1", c.agent, c.cwd, 4242)
			batches := c.batches(t, "s1")
			publish(r.term, batches)
			r.flush()
			st := read(t, r.st)
			seen := map[string]bool{}
			for _, p := range batches {
				if p.Conversation == "" || seen[p.Conversation] {
					continue
				}
				seen[p.Conversation] = true
				got := st.conversationOf(t, "s1", p.Conversation).Title
				if want := wantTitle(batches, p.Conversation, "s1"); got != want {
					t.Errorf("conversation %s: title %q, want %q", p.Conversation, got, want)
				}
				t.Logf("%s %s: %q", c.name, p.Conversation, got)
			}
			if c.main != "" {
				if got := st.conversationOf(t, "s1", c.main).Title; got != c.want {
					t.Errorf("main conversation: title %q, want %q", got, c.want)
				}
			}
			if want := pinned[c.name]; want != "" {
				found := false
				for _, cv := range st.convs {
					found = found || cv.Title == want
				}
				if !found {
					t.Errorf("no conversation titled %q", want)
				}
			}
		})
	}
}

func prompt(id, text string) harness.Item {
	return harness.Item{ID: id, TurnID: id, Kind: harness.KindUser, At: t0, User: &harness.UserBody{Text: text, Source: "desk"}}
}

func batch(conv string, gen uint64, title string, items ...harness.Item) engine.Published {
	return engine.Published{Session: "s1", Adapter: "omp", Conversation: conv, Named: true, Generation: gen, Mapped: true,
		Title: title, Items: items}
}

func titleOf(t *testing.T, r *rig, conv string) string {
	t.Helper()
	r.flush()
	return read(t, r.st).conversationOf(t, "s1", conv).Title
}

func TestTitleFollowsTheOrder(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{})
	defer r.close()
	r.session("s1", "omp", "/p", 10)
	r.term.Published(batch("c1", 0, "", prompt("u0", "/model opus")))
	if got := titleOf(t, r, "c1"); got != "s1" {
		t.Fatalf("before any subject: %q", got)
	}
	r.term.Published(batch("c1", 0, "", prompt("u1", "Fix the flaky parser test\nIt fails on empty input.")))
	if got := titleOf(t, r, "c1"); got != "Fix the flaky parser test" {
		t.Fatalf("from the first prompt: %q", got)
	}
	r.term.Published(batch("c1", 0, "", prompt("u2", "now add a --verbose flag")))
	if got := titleOf(t, r, "c1"); got != "Fix the flaky parser test" {
		t.Fatalf("a later prompt moved the subject: %q", got)
	}
	// The agent's title arrives late and replaces the subject; it changes
	// when the agent changes it.
	r.term.Published(batch("c1", 0, "Parser test fix", prompt("u3", "thanks")))
	if got := titleOf(t, r, "c1"); got != "Parser test fix" {
		t.Fatalf("the agent's title: %q", got)
	}
	r.term.Published(batch("c1", 0, "Parser and lexer fixes", prompt("u4", "and the lexer")))
	if got := titleOf(t, r, "c1"); got != "Parser and lexer fixes" {
		t.Fatalf("the agent's new title: %q", got)
	}
	// A name the person gives afterwards wins, and stays.
	r.term.SessionChanged(session.Session{ID: "s1", Name: "lexer", Named: true, Agent: "omp", Cwd: "/p", Status: "running", Managed: true})
	if got := titleOf(t, r, "c1"); got != "lexer" {
		t.Fatalf("after naming: %q", got)
	}
	r.term.Published(batch("c1", 0, "Lexer only", prompt("u5", "more")))
	if got := titleOf(t, r, "c1"); got != "lexer" {
		t.Fatalf("a later agent title replaced the name: %q", got)
	}
}

// A name given before the first prompt is the title from the start, also
// when it reads like the agent's name.
func TestNameGivenBefore(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{})
	defer r.close()
	r.session("s1", "omp", "/p", 10)
	r.mu.Lock()
	r.info["s1"] = session.Session{ID: "s1", Name: "OMP", Named: true, Agent: "omp", Cwd: "/p", Status: "running", Managed: true}
	r.mu.Unlock()
	r.term.Published(batch("c1", 0, "Parser fix", prompt("u1", "fix the parser")))
	if got := titleOf(t, r, "c1"); got != "OMP" {
		t.Fatalf("a given name: %q", got)
	}
}

// /new is another conversation, with a subject of its own; the first
// keeps its own.
func TestNewConversationHasItsOwnSubject(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{})
	defer r.close()
	r.session("s1", "omp", "/p", 10)
	r.term.Published(batch("c1", 0, "", prompt("u1", "fix the parser")))
	r.flush()
	r.term.Published(batch("c2", 1, "", prompt("v1", "write the release notes")))
	if got := titleOf(t, r, "c2"); got != "write the release notes" {
		t.Fatalf("the new conversation: %q", got)
	}
	if got := titleOf(t, r, "c1"); got != "fix the parser" {
		t.Fatalf("the first conversation: %q", got)
	}
}

// After a restart the helper may read only the end of a long history: the
// subject the store holds stands, against the default name and a later
// prompt, and an agent's title read again is the same one.
func TestTitleAfterRestart(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, dir, Options{})
	r.session("s1", "omp", "/p", 10)
	r.term.Published(batch("c1", 0, "", prompt("u1", "fix the parser")))
	r.term.Published(batch("c2", 1, "Release notes", prompt("v1", "write the release notes")))
	r.flush()
	r.close()

	r = newRig(t, dir, Options{})
	defer r.close()
	r.session("s1", "omp", "/p", 10)
	r.term.Published(batch("c1", 0, "", prompt("u9", "and the lexer")))
	if got := titleOf(t, r, "c1"); got != "fix the parser" {
		t.Fatalf("after a restart: %q", got)
	}
	r.term.Published(batch("c2", 1, "", prompt("v9", "one more")))
	if got := titleOf(t, r, "c2"); got != "Release notes" {
		t.Fatalf("the agent's title after a restart: %q", got)
	}
}
