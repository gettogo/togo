package daemon

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The helper starts while tmux is slow to take its key bindings. An agent
// followed on its own stream asks for the user meanwhile: the phone hears of
// it then, not once tmux answered, and it is not lost.
func TestAPushIsSentWhileTheStartWaitsForTmux(t *testing.T) {
	env := newRestartEnv(t)
	t.Setenv("TOGO_HOME", env.togoHome)
	c := env.daemon(t)
	s, err := c.API.Sessions.Create(t.Context(), session.CreateOpts{Agent: "claude", Cwd: "~/proj"})
	if err != nil {
		t.Fatal(err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	box, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key := base64.RawURLEncoding.EncodeToString(pub)
	if err := c.Push.Devices().Put(wire.Device{PairParams: wire.PairParams{DeviceID: "phone", X25519: base64.RawURLEncoding.EncodeToString(box.PublicKey().Bytes()), ApprovalKey: key,
		APNsToken: strings.Repeat("ab", 32), RelayURL: "https://relay.example"}}); err != nil {
		t.Fatal(err)
	}
	var sent atomic.Int64
	c.Sender.Client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		sent.Add(1)
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
	})}

	held, release := filepath.Join(env.home, "held"), filepath.Join(env.home, "release")
	slow := filepath.Join(env.home, "slow-tmux")
	script := "#!/bin/sh\ncase \"$*\" in *bind-key*) : > '" + held + "'; while [ ! -e '" + release + "' ]; do /bin/sleep 0.05; done;; esac\nexec '" + env.tm.Bin + "' \"$@\"\n"
	if err := os.WriteFile(slow, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	env.tm.Bin = slow
	finish := c.Start(t.Context())
	t.Cleanup(func() {
		_ = os.WriteFile(release, nil, 0o600)
		finish(nil)
		c.Harness.Unload(s.ID)
	})
	waitFor(t, func() bool { _, err := os.Stat(held); return err == nil })
	id := s.ID
	c.Hub.Publish(wire.EventNotify, &id, wire.NotifyEvent{Title: "OpenCode asks", Level: wire.LevelNeedsYou})
	waitFor(t, func() bool { return sent.Load() > 0 })
	if _, err := os.Stat(release); err == nil {
		t.Fatal("the start did not wait, so the test proves nothing")
	}
}
