package apifed

import (
	"bytes"
	"context"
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
	"github.com/gettogo/togo/helper/internal/session"
)

// The conversations of the recorded stream (adapters/opencode/testdata/v2/
// events.sse, a real OpenCode 2.2.5): the terminal made the second after
// the first, as /new and a prompt do.
const (
	recordedFirst  = "ses_e486a146dffek2N07HBeeD8gCa"
	recordedSecond = "ses_togoprobe0000000000000001"
)

// recordedStream is the recorded events, split before the first event of
// the second conversation.
func recordedStream(t *testing.T) (first, second []json.RawMessage) {
	t.Helper()
	raw, err := os.ReadFile("../../adapters/opencode/testdata/v2/events.sse")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range bytes.Split(raw, []byte("\n")) {
		data, ok := bytes.CutPrefix(line, []byte("data: "))
		switch {
		case !ok:
		case len(second) > 0 || bytes.Contains(data, []byte(recordedSecond)):
			second = append(second, data)
		default:
			first = append(first, data)
		}
	}
	return first, second
}

// through cuts events after the nth one of a type.
func through(t *testing.T, events []json.RawMessage, typ string, n int) (upTo, rest []json.RawMessage) {
	t.Helper()
	for i, ev := range events {
		if bytes.Contains(ev, []byte(`"type": "`+typ+`"`)) {
			if n--; n == 0 {
				return events[:i+1], events[i+1:]
			}
		}
	}
	t.Fatalf("the recording has too few %s", typ)
	return nil, nil
}

type unopened struct {
	*enginetest.Rig
	t *testing.T
}

func startUnopened(t *testing.T, cwd string) unopened {
	t.Helper()
	u := launchUnopened(t, enginetest.Options{Cwd: cwd})
	u.connected()
	return u
}

// launchUnopened is startUnopened as the launch leaves it: it does not wait
// for the helper to follow the agent.
func launchUnopened(t *testing.T, o enginetest.Options) unopened {
	t.Helper()
	o.Agent, o.ID, o.Home, o.Unopened = "opencode2", enginetest.NewID(), t.TempDir(), true
	r := enginetest.New(t, o)
	if err := os.MkdirAll(filepath.Dir(r.API().Journal()), 0o755); err != nil {
		t.Fatal(err)
	}
	return unopened{r, t}
}

// connected waits for the helper to follow the agent's stream.
func (u unopened) connected() {
	u.wait("the agent's stream is followed", func() bool { return u.API().Streams() == 1 })
}

func (u unopened) wait(what string, ok func() bool) {
	u.t.Helper()
	// Not the rig's own reads: they open the chat.
	for deadline := time.Now().Add(support.DriveLimit); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			u.t.Fatalf("not in time: %s\nchat: %q\nkept: %q", what, u.said(), u.kept())
		}
	}
}

func (u unopened) tell(events []json.RawMessage) {
	for _, ev := range events {
		u.API().Append(ev)
	}
}

// said opens the chat as the app does and joins what it says.
func (u unopened) said() string {
	res, err := u.Engine.Open(context.Background(), u.Sub, u.ID, 0, 200)
	if err != nil {
		return "open: " + err.Error()
	}
	latest := map[string]harness.Item{}
	var order []string
	for _, it := range res.Items {
		if _, ok := latest[it.ID]; !ok {
			order = append(order, it.ID)
		}
		latest[it.ID] = it
	}
	var out []string
	for _, id := range order {
		switch it := latest[id]; {
		case it.User != nil:
			out = append(out, "user: "+it.User.Text)
		case it.Assistant != nil:
			out = append(out, "agent: "+it.Assistant.Text)
		}
	}
	return strings.Join(out, "\n")
}

func (u unopened) kept() string {
	b, _ := os.ReadFile(filepath.Join(u.TogoHome, "run", "harness", u.ID+".conversation"))
	return string(b)
}

// Texts of the recording.
const (
	firstReply   = "agent: Done. `a.txt` created with `hi`."
	secondReply  = "agent: ok"
	secondsReply = "agent: second"
)

// The desk's first turn ends before any app opened the chat. Two sessions
// work in one folder: each keeps its own conversation, and shows it when it
// is opened, after a helper restart too. A conversation the terminal makes
// after that (/new) takes the chat over.
func TestOpenCode2OpenedAfterTheDesksFirstTurn(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	first, second := recordedStream(t)
	turn, _ := through(t, first, "session.execution.succeeded", 1)
	other, _ := through(t, second, "session.execution.succeeded", 1)
	a, b := startUnopened(t, cwd), startUnopened(t, cwd)
	a.tell(turn)
	b.tell(other)
	a.wait("the first session's conversation is kept", func() bool { return a.kept() == recordedFirst })
	b.wait("the second session's conversation is kept", func() bool { return b.kept() == recordedSecond })

	// b is first opened by the next helper.
	b.Restart()
	a.wait("the first session's turn", func() bool { return strings.Contains(a.said(), firstReply) })
	b.wait("the second session's turn", func() bool { return strings.Contains(b.said(), secondReply) })
	if got := a.said(); strings.Contains(got, secondReply) || strings.Count(got, "user: ") != 1 {
		t.Errorf("the first session shows %q", got)
	}
	if got := b.said(); strings.Contains(got, firstReply) || strings.Count(got, "user: ") != 1 {
		t.Errorf("the second session shows %q", got)
	}
	if a.kept() != recordedFirst || b.kept() != recordedSecond {
		t.Errorf("kept %q and %q", a.kept(), b.kept())
	}

	// /new at the desk, then a prompt.
	a.tell(second)
	a.wait("the new conversation alone", func() bool {
		got := a.said()
		return strings.Contains(got, secondReply) && strings.Contains(got, secondsReply) && !strings.Contains(got, firstReply)
	})
	a.wait("the new conversation is kept", func() bool { return a.kept() == recordedSecond })
}

// The helper is busy with other sessions and starts this one's feed only
// after the desk's first turn is over. The agent's stream was opened before
// its terminal could take a prompt, so the turn is there, and the stream
// goes on.
func TestOpenCode2FirstTurnBeforeTheHelperGetsToTheSession(t *testing.T) {
	t.Parallel()
	first, _ := recordedStream(t)
	turn, rest := through(t, first, "session.execution.succeeded", 1)
	next, _ := through(t, rest, "session.execution.succeeded", 1)
	held := make(chan struct{})
	release := sync.OnceFunc(func() { close(held) })
	t.Cleanup(release)
	u := launchUnopened(t, enginetest.Options{Cwd: t.TempDir(), BeforeFeed: func(ctx context.Context, _, _, _ string) {
		select {
		case <-held:
		case <-ctx.Done():
		}
	}})
	u.tell(turn)
	time.Sleep(200 * time.Millisecond) // the whole turn is told
	if u.kept() != "" {
		t.Fatal("the feed is not held, so the test proves nothing")
	}
	release()
	u.wait("the conversation is kept", func() bool { return u.kept() == recordedFirst })
	u.wait("the first turn", func() bool { return strings.Contains(u.said(), firstReply) })
	u.tell(next)
	u.wait("the second turn", func() bool {
		got := u.said()
		return strings.Contains(got, "agent: Answer: blue.") && strings.Count(got, firstReply) == 1
	})
	if n := u.API().Streams(); n != 1 {
		t.Errorf("%d streams are open, want the one of the launch", n)
	}
}

// A chat first opened while the desk's first turn runs shows the prompt and
// the text so far, and the text grows without another prompt.
func TestOpenCode2OpenedDuringTheDesksFirstTurn(t *testing.T) {
	t.Parallel()
	first, _ := recordedStream(t)
	// The recorded turn that counts, as the conversation's first.
	created, rest := through(t, first, "session.created", 1)
	_, rest = through(t, rest, "session.execution.succeeded", 2)
	begun, rest := through(t, rest, "session.text.delta", 1)
	more, end := through(t, rest, "session.text.ended", 1)
	u := startUnopened(t, t.TempDir())
	u.tell(created)
	u.tell(begun)
	u.wait("the conversation is kept", func() bool { return u.kept() == recordedFirst })
	var was string
	u.wait("the text so far", func() bool {
		was = u.said()
		return strings.Contains(was, "user: ") && strings.Contains(was, "agent: 1\n2\n3")
	})
	u.tell(more)
	u.wait("the text grows", func() bool { got := u.said(); return len(got) > len(was) && strings.Contains(got, "\n12\n13") })
	u.tell(end)
}

// Only a session of an agent that is told of by its own server's stream is
// followed before an app opens it, and one that is served is not again.
func TestOnlyAnAgentsOwnStreamIsFollowedEarly(t *testing.T) {
	t.Parallel()
	u := startUnopened(t, t.TempDir())
	for _, tt := range []struct {
		agent   string
		managed bool
		want    bool
	}{{"opencode", true, true}, {"opencode", false, false}, {"kilo", true, true}, {"claude", true, false}, {"codex", true, false}} {
		info := session.Session{ID: "s_other", Agent: tt.agent, Managed: tt.managed, Command: []string{tt.agent}}
		if got := u.Engine.OwnStream(info); got != tt.want {
			t.Errorf("%+v: followed early %v", tt, got)
		}
	}
	u.wait("the session is served", func() bool { return u.Engine.Serving(u.ID) })
	if u.Engine.OwnStream(session.Session{ID: u.ID, Agent: "opencode", Managed: true}) {
		t.Error("a session that is served is asked for again")
	}
}
