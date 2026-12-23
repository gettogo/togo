package approval

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gettogo/togo/helper/internal/tmux"
)

// panePlay plays recorded screens back: draw gives the recording for the
// state the keys have led to, with words in its field, and key takes one
// key. desk, when set, runs before each capture and each key, as a person
// at the terminal would, with how many key calls went out so far.
type panePlay struct {
	mu    sync.Mutex
	draw  func() string
	key   func(literal bool, k string)
	desk  func(calls int)
	calls [][]string
}

func (p *panePlay) ListSessions(context.Context) ([]tmux.SessionInfo, error) { return nil, nil }
func (p *panePlay) PasteText(context.Context, string, string) error {
	return errors.New("no paste here")
}

func (p *panePlay) CapturePane(context.Context, string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.desk != nil {
		p.desk(len(p.calls))
	}
	return p.draw(), nil
}

func (p *panePlay) SendKeys(_ context.Context, _ string, literal bool, keys ...string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, keys)
	for _, k := range keys {
		p.key(literal, k)
	}
	return nil
}

func (p *panePlay) pressed(key string) bool {
	return slices.ContainsFunc(p.calls, func(k []string) bool { return slices.Contains(k, key) })
}

// recording is a capture kept for detect ("copilot/real-…") or with an
// adapter ("copilot/testdata/screens/real-…").
func recording(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join("..", "detect", "testdata", name+".txt")
	if strings.Contains(name, "/testdata/") {
		path = filepath.Join("..", "harness", "adapters", name+".txt")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// swapped is s with from, which must be in it, as to.
func swapped(t *testing.T, s, from, to string) string {
	t.Helper()
	if !strings.Contains(s, from) {
		t.Fatalf("the recording does not hold %q", from)
	}
	return strings.Replace(s, from, to, 1)
}

// stopped checks that an answer ended short of the key that gives it: in
// doubt when a key had gone out, and saying why.
func stopped(t *testing.T, name string, p *panePlay, err error, why string) {
	t.Helper()
	var ae *AskError
	var de *DoubtError
	if !errors.As(err, &ae) || why != "" && ae.Msg != why {
		t.Errorf("%s: err %v, want %q", name, err, why)
	}
	if errors.As(err, &de) != (len(p.calls) > 0) {
		t.Errorf("%s: err %#v after %d key calls", name, err, len(p.calls))
	}
}

// crushPane is a panePlay in a session of the agent named.
type crushPane struct {
	panePlay
	agent string
}

func (p *crushPane) ListSessions(context.Context) ([]tmux.SessionInfo, error) {
	return []tmux.SessionInfo{{Name: typedSession, Agent: p.agent}}, nil
}
