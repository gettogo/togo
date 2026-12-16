package source

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// Hold the first emit while another call arrives. Drain must see both
// sides of the handoff, including a startup call still being mapped.
func TestHookStartupHandoff(t *testing.T) {
	env, _ := testEnv(t)
	bus := NewBus()
	id := env.SessionID
	send := func(n int) {
		bus.Deliver(id, Payload{Kind: BusHook, Data: []byte(fmt.Sprint(n))})
	}
	send(1)
	bus.Expect(id, BusHook, "hooks")
	send(2)
	if bus.Drain("", 0) {
		t.Fatal("the starting reader was not counted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	begun, proceed, stopped := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var got []string
	h := NewHook("hook", bus)
	spec := sspec("hooks", map[string]any{})
	go func() {
		defer close(stopped)
		_ = h.Watch(ctx, spec, env, func(rec harness.Record) {
			if len(got) == 0 {
				close(begun)
				select {
				case <-proceed:
				case <-ctx.Done():
					return
				}
			}
			got = append(got, string(rec.Data))
		})
	}()
	select {
	case <-begun:
	case <-time.After(5 * time.Second):
		t.Fatal("no startup payload")
	}
	if bus.Drain(id, 0) {
		t.Error("drained during the first emit")
	}
	send(3)
	close(proceed)
	if !bus.Drain(id, 5*time.Second) {
		t.Fatal("reader did not finish")
	}
	cancel()
	<-stopped
	// A replacement reader gets only the gap, never a second copy of
	// what the earlier one has already stored.
	send(4)
	ctx2, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	_ = h.Watch(ctx2, spec, env, func(rec harness.Record) {
		got = append(got, string(rec.Data))
		stop()
	})
	if !slices.Equal(got, []string{"1", "2", "3", "4"}) {
		t.Fatalf("handoff order %v", got)
	}
}

func TestHookStartupBoundsAndForget(t *testing.T) {
	var q pendingHooks
	for i := 0; i < backlogSize+7; i++ {
		q.push(Payload{Data: []byte(fmt.Sprint(i))})
	}
	if len(q.items) != backlogSize || string(q.items[0].Data) != "7" {
		t.Fatal("retained the wrong end of the burst")
	}
	large := make([]byte, MaxPayload)
	for range backlogBytes/MaxPayload + 1 {
		q.push(Payload{Data: large})
	}
	if q.bytes != backlogBytes || len(q.items) != backlogBytes/MaxPayload {
		t.Fatal("large payloads exceeded the byte bound")
	}
	bus := NewBus()
	bus.Expect("s", BusHook, "hooks")
	bus.Deliver("s", Payload{Kind: BusStatusline, Data: []byte("{}")})
	if !bus.Drain("", 0) {
		t.Fatal("an unserved status line held up exit")
	}
	bus.Deliver("s", Payload{Kind: BusHook, Data: []byte("{}")})
	bus.Forget("s")
	if !bus.Drain("", 0) || len(bus.backlog) != 0 {
		t.Fatal("removed session still has pending calls")
	}
}

// Two feeds can filter different events from the same stream. A reader
// that starts later still needs the calls its sibling has already read.
func TestHookStartupSiblingReaders(t *testing.T) {
	bus := NewBus()
	key := busKey{"s", BusHook}
	for _, name := range []string{"a", "b"} {
		bus.Expect("s", BusHook, name)
	}
	bus.Deliver("s", Payload{Kind: BusHook, Data: []byte("1")})
	a, first := bus.subscribe(t.Context(), key, "a")
	if len(first) != 1 || string(first[0].Data) != "1" {
		t.Fatal("missing first call")
	}
	bus.done(a)
	bus.Deliver("s", Payload{Kind: BusHook, Data: []byte("2")})
	select {
	case p := <-a.ch:
		if string(p.Data) != "2" {
			t.Fatal("wrong live call")
		}
		bus.done(a)
	default:
		t.Fatal("missing live call")
	}
	bus.unsubscribe(key, a)
	if bus.Drain("s", 0) {
		t.Fatal("drained before b started")
	}
	replacement, old := bus.subscribe(t.Context(), key, "a")
	if len(old) != 0 {
		t.Fatal("a received the burst twice")
	}
	b, both := bus.subscribe(t.Context(), key, "b")
	if len(both) != 2 || string(both[0].Data) != "1" || string(both[1].Data) != "2" {
		t.Fatal("b did not get both calls in order")
	}
	for range both {
		bus.done(b)
	}
	if !bus.Drain("s", 0) {
		t.Fatal("finished readers still hold up exit")
	}
	bus.unsubscribe(key, replacement)
	bus.unsubscribe(key, b)
}

// Neither reader need have subscribed yet when a pane respawns. On
// failure, calls before and during the attempt are still one stream.
func TestHookStartupAcrossRespawn(t *testing.T) {
	for _, replaced := range []bool{false, true} {
		bus := NewBus()
		key := busKey{"s", BusHook}
		send := func(n string) { bus.Deliver("s", Payload{Kind: BusHook, Data: []byte(n)}) }
		bus.Expect("s", BusHook, "hooks")
		send("1")
		bus.ExpectReplacement("s", BusHook, "hooks")
		send("2")
		if bus.FinishReplacement("s", replaced) != replaced {
			t.Fatal("wrong decision to start a replacement")
		}
		send("3")
		sub, batch := bus.subscribe(t.Context(), key, "hooks")
		var got []string
		for _, p := range batch {
			got = append(got, string(p.Data))
			bus.done(sub)
		}
		want := []string{"1", "2", "3"}
		if replaced {
			want = want[1:]
		}
		if !slices.Equal(got, want) || !bus.Drain("", 0) {
			t.Fatalf("replaced=%v: got %v, want %v and an empty queue", replaced, got, want)
		}
		bus.unsubscribe(key, sub)
	}
}
