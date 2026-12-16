package store

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

var ctx = context.Background()

// testClock moves only when a test moves it, so ages and retention are exact.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func testOptions(dir string) (Options, *testClock) {
	clock := &testClock{now: time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)}
	var n atomic.Int64
	return Options{
		Dir:         dir,
		HostID:      "h1",
		Now:         clock.Now,
		NewID:       func() string { return fmt.Sprintf("i%d", n.Add(1)) },
		BusyTimeout: 200 * time.Millisecond,
	}, clock
}

func openTest(t *testing.T) (*Store, *testClock) {
	t.Helper()
	opts, clock := testOptions(t.TempDir())
	s, err := Open(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	t.Cleanup(func() { checkStoredValues(t, s) })
	return s, clock
}

func reopen(t *testing.T, s *Store) *Store {
	t.Helper()
	opts := s.opts
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s2.Close() })
	t.Cleanup(func() { checkStoredValues(t, s2) })
	return s2
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// seedConversation makes an online terminal conversation at generation g1
// with an empty draft at revision 1.
func seedConversation(t *testing.T, s *Store, id string) {
	t.Helper()
	err := s.RecordReading(ctx, Reading{ConversationID: id, Conversation: &ConversationUpdate{
		ProjectID: "p", Title: "Checkout", Agent: "pi", Route: "terminal", Generation: "g1", Availability: "online",
		Actions: allOffered}})
	if err != nil {
		t.Fatal(err)
	}
}

// feed is a test source that remembers its position, like an adapter would.
type feed struct {
	s            *Store
	conversation string
	name, file   string
	pos          int64
}

func newFeed(s *Store, conversation string) *feed {
	return &feed{s: s, conversation: conversation, name: "transcript", file: "f1"}
}

func (f *feed) mark() Mark { return Mark{Feed: f.name, Identity: f.file, Position: f.pos} }

// read commits a reading that advances the source by n and fills in the
// source fields of r.
func (f *feed) read(t *testing.T, n int64, r Reading) {
	t.Helper()
	if err := f.try(n, r); err != nil {
		t.Fatal(err)
	}
}

func (f *feed) try(n int64, r Reading) error {
	r.ConversationID, r.Feed, r.Identity, r.From, r.To = f.conversation, f.name, f.file, f.pos, f.pos+n
	if err := f.s.RecordReading(ctx, r); err != nil {
		return err
	}
	f.pos += n
	return nil
}

func receipt(t *testing.T, s *Store, id string) (state, reason string) {
	t.Helper()
	r, err := s.ReadReceipt(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return r.State, r.Reason
}

func recovered(t *testing.T, s *Store) {
	t.Helper()
	if _, err := s.Recover(ctx); err != nil {
		t.Fatal(err)
	}
}

func claim(t *testing.T, s *Store, effect string, f *feed, correlation string) ClaimResult {
	t.Helper()
	res, err := s.Claim(ctx, ClaimRequest{EffectID: effect, Mark: f.mark(), Correlation: correlation})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// effectOf returns the effect a command created.
func effectOf(t *testing.T, s *Store, command string) string {
	t.Helper()
	var id string
	if err := s.read.QueryRow(`SELECT id FROM effect WHERE command = ?`, command).Scan(&id); err != nil {
		t.Fatalf("effect of %s: %v", command, err)
	}
	return id
}

func effectState(t *testing.T, s *Store, command string) string {
	t.Helper()
	var state string
	if err := s.read.QueryRow(`SELECT state FROM effect WHERE command = ?`, command).Scan(&state); err != nil {
		t.Fatalf("effect of %s: %v", command, err)
	}
	return state
}

func messageState(t *testing.T, s *Store, id string) string {
	t.Helper()
	var state string
	if err := s.read.QueryRow(`SELECT state FROM message WHERE id = ?`, id).Scan(&state); err != nil {
		t.Fatal(err)
	}
	return state
}

func requestState(t *testing.T, s *Store, id string) (state, command string) {
	t.Helper()
	if err := s.read.QueryRow(`SELECT state, command FROM request WHERE id = ?`, id).Scan(&state, &command); err != nil {
		t.Fatal(err)
	}
	return state, command
}

func send(t *testing.T, s *Store, command, text string) workspace.Receipt {
	t.Helper()
	r, err := s.Accept(ctx, "phone", command, Send{ConversationID: "c1", Generation: "g1", Mode: "queue", Content: &Content{Text: text}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// openRequest starts run u1 and opens request q1 in it with two choices,
// returning the store's request ID.
func openRequest(t *testing.T, f *feed, native string) string {
	t.Helper()
	f.read(t, 1, Reading{
		Runs: []RunUpdate{{Native: "u1", Phase: "waiting", StartedAt: time.Unix(1, 0)}},
		Requests: []RequestUpdate{{RunNative: "u1", Native: native, Question: "Run the tests?", ResponseMode: "live", State: "open",
			Action:  workspace.Action{Kind: "command", Target: "shop", Command: "npm test"},
			Choices: []workspace.Choice{{ID: "once", Label: "Allow once"}, {ID: "deny", Label: "Deny"}}}},
	})
	var id string
	if err := f.s.read.QueryRow(`SELECT r.id FROM request r JOIN run u ON u.id = r.run WHERE u.native = 'u1' AND r.native = ?`, native).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func answer(t *testing.T, s *Store, command, request, choice string) workspace.Receipt {
	t.Helper()
	var run string
	var n int64
	if err := s.read.QueryRow(`SELECT run, rev FROM request WHERE id = ?`, request).Scan(&run, &n); err != nil {
		t.Fatal(err)
	}
	r, err := s.Accept(ctx, "phone", command, Answer{ConversationID: "c1", Generation: "g1", RunID: run, RequestID: request,
		RequestRev: rev(n), ChoiceID: choice})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

type Receipt = workspace.Receipt

var (
	time1 = time.Unix(1, 0)
	time2 = time.Unix(2, 0)
)

type Event = workspace.Event

func actionFor() workspace.Action {
	return workspace.Action{Kind: "command", Target: "shop", Command: "npm test"}
}

func choicesFor() []workspace.Choice {
	return []workspace.Choice{{ID: "once", Label: "Allow once"}, {ID: "deny", Label: "Deny"}}
}

// identity returns the kind, ID and revision of any record.
func identity(item workspace.Item) workspace.Identity {
	switch v := item.(type) {
	case *workspace.Conversation:
		return v.Identity
	case *workspace.Draft:
		return v.Identity
	case *workspace.Message:
		return v.Identity
	case *workspace.Run:
		return v.Identity
	case *workspace.Request:
		return v.Identity
	case *workspace.Receipt:
		return v.Identity
	}
	return workspace.Identity{}
}

var allOffered = map[string]Offer{"send": {Available: true}, "queue": {Available: true}, "answer": {Available: true}, "stop": {Available: true}}
