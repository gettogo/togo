package engine

import (
	"context"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// Binding cannot publish a route for the retiring endpoint or block
// its replacement. No prompt is sent during a change of ownership.
func TestBindPiDuringEndpointReplacement(t *testing.T) {
	const id = "s_pi_endpoints"
	p := &inputPane{}
	e := New(Config{Typist: p, Screen: p.Screen})
	defer retireTarget(id)
	ad := &adapter{Adapter: &spec.Adapter{Adapter: "pi"}, origin: "built-in"}
	type unusedRoute struct{ PromptRoute }
	done := make(chan bool, 1)
	go func() {
		for range 500 {
			ctx, cancel := context.WithCancel(t.Context())
			s := &sess{id: id, e: e, ctx: ctx, cancel: cancel, ad: ad, gateOK: true}
			e.mu.Lock()
			e.sessions[id] = s
			e.mu.Unlock()
			changed := make(chan struct{})
			go func() { e.restart(id); close(changed) }()
			target, _ := e.BindPi(ctx, id, unusedRoute{})
			<-changed
			cancel()
			if target != nil {
				if target.Current() {
					done <- false
					return
				}
				target.Handback()
			}
		}
		done <- true
	}()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("retired endpoint is still current")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("binding and endpoint replacement blocked each other")
	}
}
