package daemon

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
)

// Every running managed session is served, the most recently active
// first, a few at a time; one that never finishes starting holds up no
// other; ended and unmanaged ones are left alone; a kick serves one
// created later.
func TestServeLoopServesEveryRunningSession(t *testing.T) {
	now := time.Now()
	sessions := []session.Session{
		{ID: "old", Managed: true, Status: "running", CreatedAt: now.Add(-time.Hour)},
		{ID: "busy", Managed: true, Status: "running", CreatedAt: now.Add(-2 * time.Hour), ActivityHistory: []float64{0, 0.9}},
		{ID: "stuck", Managed: true, Status: "running", CreatedAt: now},
		{ID: "ended", Managed: true, Status: "ended", CreatedAt: now},
		{ID: "mine", Managed: false, Status: "running", CreatedAt: now},
	}
	for i := 0; i < 20; i++ {
		sessions = append(sessions, session.Session{ID: "idle" + string(rune('a'+i)), Managed: true, Status: "running",
			CreatedAt: now.Add(-time.Duration(i+3) * time.Hour)})
	}
	var mu sync.Mutex
	list := sessions
	served := map[string]int{}
	release := make(chan struct{})
	serve := func(_ context.Context, id string) {
		if id == "stuck" {
			<-release
		}
		mu.Lock()
		served[id]++
		mu.Unlock()
	}
	ctx, cancel := context.WithCancel(context.Background())
	kick := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveLoop(ctx, func(context.Context) ([]session.Session, error) {
			mu.Lock()
			defer mu.Unlock()
			return append([]session.Session(nil), list...), nil
		}, serve, kick, time.Hour, servePlan{})
	}()
	wait := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			mu.Lock()
			good := ok()
			mu.Unlock()
			if good {
				return
			}
		}
		t.Fatalf("%s: served %v", what, served)
	}
	wait("every running session but the stuck one", func() bool { return len(served) == 22 })
	if served["ended"] != 0 || served["mine"] != 0 {
		t.Fatalf("served %v", served)
	}
	// Starts are handed out in this order; they run side by side.
	if first := byActivity(sessions); first[0].ID != "busy" || first[1].ID != "stuck" || first[2].ID != "old" {
		t.Fatalf("order %s %s %s", first[0].ID, first[1].ID, first[2].ID)
	}
	mu.Lock()
	list = append(list, session.Session{ID: "new", Managed: true, Status: "running", CreatedAt: now})
	mu.Unlock()
	kick <- struct{}{}
	wait("a session created later", func() bool { return served["new"] == 1 })
	close(release)
	wait("the stuck one once it starts", func() bool { return served["stuck"] == 1 })
	cancel()
	<-done
}

// Sessions with an open request are read first; a session a client reads
// overtakes every one still waiting, without waiting for a slot.
func TestServeLoopReadsWhatAClientReadsFirst(t *testing.T) {
	now := time.Now()
	var sessions []session.Session
	for i := 0; i < 10; i++ {
		sessions = append(sessions, session.Session{ID: fmt.Sprint("s", i), Managed: true, Status: "running",
			CreatedAt: now.Add(-time.Duration(i) * time.Hour)})
	}
	var mu sync.Mutex
	var order []string
	release := make(chan struct{})
	serve := func(_ context.Context, id string) {
		mu.Lock()
		order = append(order, id)
		mu.Unlock()
		<-release
	}
	first := make(chan string, 1)
	plan := servePlan{first: first, asks: func(id string) bool { return id == "s7" }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveLoop(ctx, func(context.Context) ([]session.Session, error) { return sessions, nil }, serve, make(chan struct{}), time.Hour, plan)
	}()
	served := func(n int) []string {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			mu.Lock()
			got := append([]string(nil), order...)
			mu.Unlock()
			if len(got) >= n {
				return got
			}
		}
		t.Fatalf("served %v, want %d", order, n)
		return nil
	}
	// The first slots run side by side: s7 is among them.
	time.Sleep(50 * time.Millisecond)
	if got := served(serveAllAtOnce); !slices.Contains(got, "s7") || len(got) != serveAllAtOnce {
		t.Fatalf("first served %v, want s7 (open request) among them and %d at once", got, serveAllAtOnce)
	}
	first <- "s9"
	if got := served(serveAllAtOnce + 1); got[serveAllAtOnce] != "s9" {
		t.Fatalf("served %v, want s9 (a client reads it) next", got)
	}
	close(release)
	served(len(sessions))
	cancel()
	<-done
}

// A history read is let go once all but a page of it is written, or when
// the wait for it ends; a backlog that cannot be told holds nothing up.
func TestAwaitWrittenWaitsForTheBacklog(t *testing.T) {
	left := 1000
	backlog := func(_ context.Context, id string) (int, error) {
		if id != "s" {
			return 0, fmt.Errorf("unknown %s", id)
		}
		left -= 300
		return left, nil
	}
	awaitWritten(context.Background(), backlog, "s")
	if left > serveBacklog {
		t.Fatalf("let go with %d entries unwritten", left)
	}
	awaitWritten(context.Background(), backlog, "unknown")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	awaitWritten(ctx, func(context.Context, string) (int, error) { return 5000, nil }, "s")
	if time.Since(start) > 2*time.Second {
		t.Fatal("waited past the end of the wait")
	}
}

func TestServeFirstReportsAFullQueue(t *testing.T) {
	c := &Components{serveFirst: make(chan string, 1)}
	if !c.ServeFirst("other") || c.ServeFirst("target") {
		t.Fatal("second request should be retried")
	}
	if <-c.serveFirst != "other" || !c.ServeFirst("target") || <-c.serveFirst != "target" {
		t.Fatal("lost a priority request")
	}
}
