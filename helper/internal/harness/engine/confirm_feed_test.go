package engine

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/spec"
	"github.com/gettogo/togo/helper/internal/session"
)

// feedSess is a session with one feed that reads a conversation's past.
func feedSess(kinds spec.Kinds, run *feedRun) *sess {
	return &sess{
		ad:    &adapter{Adapter: &spec.Adapter{Feeds: map[string]spec.Feed{"events": {Kinds: kinds, History: &spec.History{}}}}},
		feeds: map[string]*feedRun{"events": run},
	}
}

// The wait for a prompt's record is not over, past its end, while a stream
// feed has not been reached since the agent started (its dial is refused
// while the agent does not listen): the first record reads the past. It is
// over at once for a feed whose route answered with a refusal (a 404), a
// feed that is not a stream (files, hooks), and one that delivered.
func TestWaitForTheRecordLastsOnlyWhileAStreamFeedIsNotReached(t *testing.T) {
	t.Parallel()
	sse, file := spec.Kinds{SSE: &spec.HTTP{}}, spec.Kinds{File: &spec.File{}}
	past := time.Now().Add(-time.Second)
	cases := []struct {
		name  string
		kinds spec.Kinds
		run   feedRun
		over  bool
	}{
		{"dial refused so far", sse, feedRun{stream: true}, false},
		{"route answered 404", sse, feedRun{stream: true, refused: true}, true},
		{"stream delivered", sse, feedRun{stream: true, live: true}, true},
		{"file-followed feed, silent until the file grows", file, feedRun{}, true},
	}
	for _, c := range cases {
		s := feedSess(c.kinds, &c.run)
		clock := &confirmClock{limit: time.Now().Add(time.Hour)}
		s.mu.Lock()
		got := clock.overLocked(s, past)
		s.mu.Unlock()
		if got != c.over {
			t.Errorf("%s: over = %v, want %v", c.name, got, c.over)
		}
	}
	// The wait ends at the cap whatever the feed does.
	s := feedSess(sse, &feedRun{stream: true})
	clock := &confirmClock{limit: past}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !clock.overLocked(s, past) {
		t.Error("a wait is not over at the cap")
	}
}

// When the past cannot be read and the reads are used up, the conversation
// kept for resuming goes: it does not stay for the life of the session.
func TestResumeIsClearedWhenTheReadsAreUsedUp(t *testing.T) {
	t.Parallel()
	const id = "s_fakehistrs"
	home, togo := t.TempDir(), t.TempDir()
	route := &pagedRoute{size: 5, cursor: func(o int) string { return "" }, fail: map[int]bool{0: true}}
	srv := httptest.NewServer(route)
	t.Cleanup(srv.Close)
	e := New(Config{
		Sessions: fakeSessions{id: session.Session{ID: id, Agent: "fakehistw", Managed: true, Cwd: home, Command: []string{"fakehistw"}}},
		Typist:   &seqPane{}, Marker: &fakeMarker{}, Home: home, TogoHome: togo,
		LoginPath: func(context.Context) string { return "/bin:/usr/bin" },
		Log:       &Log{NewEpoch: func() string { return "e1" }}, Scale: 0.1,
	})
	t.Cleanup(func() { e.Forget(id) })
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	e.eps.mu.Lock()
	e.eps.byID = map[string]endpoint{id: {kind: spec.EndpointHTTP, port: port, adapter: "fakehistw"}}
	e.eps.mu.Unlock()
	if _, err := e.Describe(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	s, err := e.session(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	read := func(fails int) string {
		s.mu.Lock()
		s.resume, s.hydrated, s.histFailed, s.histFails = "A", "A", "A", fails
		s.held = &heldRecords{feed: "events"}
		gen := s.convGen
		mapper := s.ad.Feeds["events"].Mapper
		s.mu.Unlock()
		e.hydrate(s, mapper, "events", "A", gen)
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.resume
	}
	if got := read(0); got != "A" {
		t.Errorf("resume = %q after a failed read with tries left, want it kept", got)
	}
	if got := read(historyRetries - 1); got != "" {
		t.Errorf("resume = %q after the last read failed, want it cleared", got)
	}
}
