// This OpenCode stand-in records reply attempts at HTTP ingress, including
// ones the daemon never sees acknowledged. The stock fakeapi records calls
// after handling them, too late to stop at this boundary.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/fakeapi"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/standin"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	args := os.Args[1:]
	if len(args) == 0 || args[0] != "serve" {
		code := standin.Run(ctx, os.Args[0], args, os.Stdin, os.Stdout, os.Stderr)
		stop()
		os.Exit(code)
	}
	home := os.Getenv("HOME")
	ln, err := net.Listen("tcp", "127.0.0.1:"+args[len(args)-1])
	if err != nil {
		log.Fatal(err)
	}

	// Give fakeapi a second, loopback-only port. This test uses a single
	// session under HOME, so the server and terminal share that journal.
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	addr := inner.Addr().(*net.TCPAddr)
	inner.Close()
	s := fakeapi.New("opencode", home)
	s.UseV2()
	s.SetModels(standin.ModelProvider, fakeapi.AvailableModel{ID: standin.ModelID, Name: standin.ModelName})
	fresh := fakeapi.FileSize(sessiongen.OpenCodeJournal(home)) == 0
	if err := s.Start(addr.Port, os.Getenv("OPENCODE_PASSWORD"), fresh); err != nil {
		log.Fatal(err)
	}
	defer s.Stop()
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: addr.String()})
	proxy.FlushInterval = -1
	front := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/form") {
			// While restarting, fail the first two reads of just the form
			// list. The permission list still succeeds.
			for _, step := range []string{"first", "second"} {
				if os.Remove(filepath.Join(home, ".fail-form-"+step)) == nil {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
			}
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/reply") {
			if err := record(home, r); err != nil {
				log.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(home, ".hold-form")); err == nil {
				<-r.Context().Done()
				return
			}
		}
		proxy.ServeHTTP(w, r)
	})}
	go func() { <-ctx.Done(); front.Close() }()
	if err := front.Serve(ln); err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func record(home string, r *http.Request) error {
	body, err := io.ReadAll(r.Body)
	r.Body.Close()
	if err != nil {
		return err
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	f, err := os.OpenFile(filepath.Join(home, ".form-posts"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	return json.NewEncoder(f).Encode(struct {
		Path string
		Body json.RawMessage
	}{r.URL.Path, body})
}
