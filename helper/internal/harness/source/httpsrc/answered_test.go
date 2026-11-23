package httpsrc

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// WithAnswered tells a stream's owner what an answered connect said, and
// stays silent for a dial that is refused (the agent does not listen yet).
func TestWithAnsweredReportsStatusesNotRefusedDials(t *testing.T) {
	t.Parallel()
	statuses := make(chan int, 8)
	ctx, cancel := context.WithTimeout(WithAnswered(context.Background(), func(s int) { statuses <- s }), 3*time.Second)
	defer cancel()
	// A closed port: the dial is refused.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	closed := ln.Addr().String()
	_ = ln.Close()
	_, err := stream(ctx, "http://"+closed+"/event", "", new(string), "events", func(harness.Record) {}, new(bool))
	if err == nil || len(statuses) != 0 {
		t.Fatalf("a refused dial: err %v, %d statuses reported", err, len(statuses))
	}
	// A route that answers 404.
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	_, err = stream(ctx, srv.URL+"/event", "", new(string), "events", func(harness.Record) {}, new(bool))
	if _, ok := err.(*StatusError); !ok {
		t.Fatalf("a 404: err %v", err)
	}
	if got := <-statuses; got != http.StatusNotFound {
		t.Errorf("reported %d, want 404", got)
	}
}
