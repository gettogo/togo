package rpc

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

type heldDelivery struct {
	db                  *store.Store
	first, second, stop chan struct{}
	hold                chan struct{}
}

func holdSends(f *fixture) (*heldDelivery, func()) {
	d := &heldDelivery{db: f.db, first: make(chan struct{}), second: make(chan struct{}), stop: make(chan struct{}), hold: make(chan struct{})}
	f.srv.AttachDelivery(f.db, d)
	return d, sync.OnceFunc(func() { close(d.hold) })
}

func (d *heldDelivery) Command(ctx context.Context, principal, id string, in store.Intent) (workspace.Receipt, error) {
	switch id {
	case "first":
		close(d.first)
		<-d.hold
	case "second":
		close(d.second)
	case "stop":
		close(d.stop)
	case "other":
	default:
		<-d.hold
	}
	return d.db.Accept(ctx, principal, id, in)
}

func reached(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatalf("%s did not reach delivery", what)
	}
}

func TestOneStreamOrdersSendsAndLetsStopThrough(t *testing.T) {
	f := newFixture(t)
	gen, other := f.conversation("chat"), f.conversation("next")
	run := startRun(t, f, "chat")
	c := f.open(1 << 20)
	d, release := holdSends(f)
	defer release()
	first := c.send("workspace.command", queue("first", "chat", gen, "one"))
	second := c.send("workspace.command", queue("second", "chat", gen, "two"))
	reached(t, d.first, "first send")
	stop := c.send("workspace.command", workspace.Command{CommandID: "stop", Op: "stop", ConversationID: "chat", Generation: gen, RunID: run.ID, RunRev: run.Rev})
	reached(t, d.stop, "stop")
	c.await(stop).ok(t, nil)
	c.call("workspace.command", queue("other", "next", other, "other")).ok(t, nil)
	select {
	case <-d.second:
		t.Error("second send overtook the first on one stream")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	c.await(first).ok(t, nil)
	c.await(second).ok(t, nil)
	prompts, err := f.db.PendingPrompts(t.Context(), "chat")
	if err != nil || len(prompts) != 2 || prompts[0].CommandID != "first" || prompts[1].CommandID != "second" {
		t.Fatal("wrong stored prompt order", prompts, err)
	}
}

func TestStopBesideAFullStream(t *testing.T) {
	f := newFixture(t)
	gen := f.conversation("chat")
	run := startRun(t, f, "chat")
	// Leave even the busy response unread until Stop reaches delivery.
	c := rawOpen(t, f)
	d, release := holdSends(f)
	defer release()
	var ids []string
	for i := range inFlight {
		name := fmt.Sprintf("held%d", i)
		ids = append(ids, c.send("workspace.command", queue(name, name, "g", "hold")))
	}
	stop := c.send("workspace.command", workspace.Command{CommandID: "stop", Op: "stop", ConversationID: "chat", Generation: gen, RunID: run.ID, RunRev: run.Rev})
	reached(t, d.stop, "stop")
	go c.read()
	c.await(stop).ok(t, nil)
	release()
	for i, id := range ids {
		r := c.await(id)
		if i == inFlight-1 {
			if r.conflict() != "busy" {
				t.Fatalf("last ordinary call did not yield to Stop: %s", r.raw)
			}
		} else {
			r.ok(t, nil)
		}
	}
}

func TestStopPassesAHeldSendWhileShutdownWaits(t *testing.T) {
	f := newFixture(t)
	gen := f.conversation("chat")
	run := startRun(t, f, "chat")
	c := f.open(1 << 20)
	d, release := holdSends(f)
	defer release()
	now := queue("first", "chat", gen, "hello")
	now.Mode = "now"
	first := c.send("workspace.command", now)
	reached(t, d.first, "held send")
	stop := c.send("workspace.command", workspace.Command{CommandID: "stop", Op: "stop", ConversationID: "chat", Generation: gen, RunID: run.ID, RunRev: run.Rev})
	reached(t, d.stop, "stop")
	var receipt workspace.Receipt
	c.await(stop).ok(t, &receipt)
	if receipt.State != "accepted" {
		t.Fatalf("stop %s", receipt.State)
	}
	done := make(chan struct{})
	go func() { f.srv.Shutdown(t.Context()); close(done) }()
	select {
	case <-done:
		t.Fatal("shutdown passed the running command")
	case <-time.After(2 * time.Second):
	}
	release()
	c.await(first).ok(t, nil)
	select {
	case <-done:
	case <-time.After(patience):
		t.Fatal("shutdown did not finish after the command replied")
	}
}

func TestSendOrderEndsAtCommitBeforeTheReply(t *testing.T) {
	f := newFixture(t)
	gen := f.conversation("chat")
	c := rawOpen(t, f)
	c.send("workspace.command", queue("one", "chat", gen, "one"))
	c.send("workspace.command", queue("two", "chat", gen, "two"))
	if !committed(t, f, "two") {
		t.Error("a blocked reply held the next send")
	}
	c.conn.Close()
	<-c.served
}
