package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"slices"
	"sync"
	"testing"
	"time"
)

const (
	helloOffer   = `{"jsonrpc":"2.0","id":1,"method":"hello","params":{"protocol":1,"client":{"name":"t","version":"1"},"capabilities":["extra.v1"]}}`
	optionalCall = `{"jsonrpc":"2.0","id":2,"method":"extra.ping","params":{}}`
)

// negotiatedHandler answers extra.ping with whether the stream negotiated extra.v1.
type negotiatedHandler struct {
	mu    sync.Mutex
	calls int
}

func (h *negotiatedHandler) Handle(ctx context.Context, method string, _ json.RawMessage) (any, *Error) {
	h.mu.Lock()
	h.calls++
	h.mu.Unlock()
	return map[string]any{"negotiated": ConnFrom(ctx).Negotiated("extra.v1"), "id": json.RawMessage(CallID(ctx))}, nil
}

func extraInfo(available bool) HelperInfo {
	info := testInfo
	info.Optional = []Optional{{Name: "extra.v1", Methods: []string{"extra.ping"}, Available: func() bool { return available }}}
	return info
}

func rawReplies(t *testing.T, info HelperInfo, h Handler, payloads ...string) [][]byte {
	t.Helper()
	var out bytes.Buffer
	if err := Serve(context.Background(), frames(t, payloads...), &out, h, info); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	var got [][]byte
	for out.Len() > 0 {
		raw, err := ReadFrame(&out)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, raw)
	}
	return got
}

func capsOf(t *testing.T, raw []byte) []string {
	t.Helper()
	var r struct {
		Result struct{ Capabilities []string } `json:"result"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	return r.Result.Capabilities
}

func TestAnOptionalCapabilityIsReturnedOnlyWhenOffered(t *testing.T) {
	plain := rawReplies(t, testInfo, &fakeHandler{}, helloV1)
	withOptional := rawReplies(t, extraInfo(true), &fakeHandler{}, helloV1)
	if !bytes.Equal(plain[0], withOptional[0]) {
		t.Fatalf("a hello that offers nothing changed:\n got %s\nwant %s", withOptional[0], plain[0])
	}
	offered := rawReplies(t, extraInfo(true), &fakeHandler{}, helloOffer)
	if got, want := capsOf(t, offered[0]), append(slices.Clone(testInfo.Capabilities), "extra.v1"); !slices.Equal(got, want) {
		t.Errorf("offered capabilities = %q, want %q", got, want)
	}
	if !slices.Equal(capsOf(t, rawReplies(t, extraInfo(false), &fakeHandler{}, helloOffer)[0]), testInfo.Capabilities) {
		t.Error("an unavailable capability was returned")
	}
	if !slices.Equal(capsOf(t, rawReplies(t, testInfo, &fakeHandler{}, helloOffer)[0]), testInfo.Capabilities) {
		t.Error("a helper without the capability returned an offer back")
	}
}

// A malformed offer is ignored, as every version 1 helper ignored the field.
func TestAMalformedOfferLeavesHelloAsBefore(t *testing.T) {
	bad := `{"jsonrpc":"2.0","id":1,"method":"hello","params":{"protocol":1,"client":{"name":"t","version":"1"},"capabilities":5}}`
	got := rawReplies(t, extraInfo(true), &fakeHandler{}, bad)
	want := rawReplies(t, testInfo, &fakeHandler{}, bad)
	if !bytes.Equal(got[0], want[0]) {
		t.Fatalf("got %s, want %s", got[0], want[0])
	}
}

func TestOptionalMethodsAreUnknownWithoutNegotiation(t *testing.T) {
	h := &negotiatedHandler{}
	for _, info := range []HelperInfo{extraInfo(true), extraInfo(false)} {
		replies := rawReplies(t, info, h, helloV1, optionalCall)
		var r struct{ Error *Error }
		if err := json.Unmarshal(replies[1], &r); err != nil || r.Error == nil || r.Error.Code != CodeMethodNotFound || r.Error.Data != nil {
			t.Errorf("unnegotiated call answered %s", replies[1])
		}
	}
	if h.calls != 0 {
		t.Errorf("handler reached %d times without negotiation", h.calls)
	}
	replies := rawReplies(t, extraInfo(true), h, helloOffer, optionalCall)
	if want := `{"jsonrpc":"2.0","id":2,"result":{"id":2,"negotiated":true}}`; string(replies[1]) != want {
		t.Errorf("negotiated call = %s, want %s", replies[1], want)
	}
}

// The first hello settles the stream; a later one cannot add or keep
// what it does not offer.
func TestTheFirstHelloSettlesNegotiation(t *testing.T) {
	available := true
	info := extraInfo(true)
	info.Optional[0].Available = func() bool { return available }
	h := &negotiatedHandler{}
	replies := rawReplies(t, info, h, helloV1, helloOffer, optionalCall)
	if slices.Contains(capsOf(t, replies[1]), "extra.v1") {
		t.Error("a second hello added a capability")
	}
	if !bytes.Contains(replies[2], []byte(`"code":-32601`)) {
		t.Errorf("call after a late offer = %s", replies[2])
	}
	replies = rawReplies(t, info, h, helloOffer, helloV1, optionalCall)
	if slices.Contains(capsOf(t, replies[1]), "extra.v1") {
		t.Error("a hello that did not offer it got it back")
	}
	if !bytes.Contains(replies[2], []byte(`"negotiated":true`)) {
		t.Errorf("negotiation was lost: %s", replies[2])
	}
}

// blockHandler holds every call until release is closed.
type blockHandler struct {
	entered chan struct{}
	release chan struct{}
}

func (h *blockHandler) Handle(context.Context, string, json.RawMessage) (any, *Error) {
	h.entered <- struct{}{}
	<-h.release
	return map[string]any{}, nil
}

// countingReader reports how many frames the server has taken.
type countingReader struct {
	mu    sync.Mutex
	r     io.Reader
	reads int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.mu.Lock()
	c.reads += n
	c.mu.Unlock()
	return n, err
}

func TestOptionalCallsRunAtMostMaxInFlightPerStream(t *testing.T) {
	info := extraInfo(true)
	info.Optional[0].MaxInFlight = 2
	h := &blockHandler{entered: make(chan struct{}, 10), release: make(chan struct{})}
	payloads := []string{helloOffer}
	for range 5 {
		payloads = append(payloads, optionalCall)
	}
	in := frames(t, payloads...)
	total := in.Len()
	r := &countingReader{r: in}
	done := make(chan error, 1)
	go func() { done <- Serve(context.Background(), r, io.Discard, h, info) }()
	for range 2 {
		<-h.entered
	}
	select {
	case <-h.entered:
		t.Fatal("a third call started while two ran")
	case <-time.After(100 * time.Millisecond):
	}
	r.mu.Lock()
	read := r.reads
	r.mu.Unlock()
	if read >= total {
		t.Error("the stream kept reading past the bound")
	}
	close(h.release)
	for range 3 {
		<-h.entered
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type bigHandler struct{}

func (bigHandler) Handle(ctx context.Context, _ string, _ json.RawMessage) (any, *Error) {
	err := ConnFrom(ctx).Notify("n", map[string]string{"x": string(bytes.Repeat([]byte("a"), 200))})
	return map[string]any{"text": string(bytes.Repeat([]byte("a"), 200)), "notify": errors.Is(err, ErrFrameTooLarge)}, nil
}

func TestAConnLimitBoundsEveryFrame(t *testing.T) {
	h := handlerFunc(func(ctx context.Context, method string, p json.RawMessage) (any, *Error) {
		if method == "limit" {
			ConnFrom(ctx).LimitFrames(150)
			return map[string]any{}, nil
		}
		return bigHandler{}.Handle(ctx, method, p)
	})
	replies := rawReplies(t, testInfo, h, helloV1,
		`{"jsonrpc":"2.0","id":2,"method":"limit"}`, `{"jsonrpc":"2.0","id":3,"method":"big"}`)
	if want := `{"jsonrpc":"2.0","id":3,"error":{"code":-32603,"message":"internal error"}}`; string(replies[2]) != want {
		t.Errorf("oversized reply = %s, want %s", replies[2], want)
	}
}

func TestAfterReplyRunsOnceTheReplyIsWrittenOrHasFailed(t *testing.T) {
	for call, want := range map[string]bool{
		// An error reply is still the reply the handler made.
		`{"jsonrpc":"2.0","id":2,"method":"missing"}`: true,
		// A result replaced by an error is not.
		`{"jsonrpc":"2.0","id":2,"method":"big"}`: false,
	} {
		var out bytes.Buffer
		var at int
		var written []bool
		h := handlerFunc(func(ctx context.Context, method string, _ json.RawMessage) (any, *Error) {
			AfterReply(ctx, func(ok bool) { at, written = out.Len(), append(written, ok) })
			if method == "big" {
				ConnFrom(ctx).LimitFrames(80)
				return map[string]string{"x": string(bytes.Repeat([]byte("a"), 100))}, nil
			}
			return nil, NewError(CodeNotFound, nil)
		})
		if err := Serve(context.Background(), frames(t, helloV1, call), &out, h, testInfo); err != nil {
			t.Fatal(err)
		}
		if len(written) != 1 || written[0] != want || at != out.Len() {
			t.Errorf("%s: written = %v at %d of %d", call, written, at, out.Len())
		}
	}
}

// The error that replaces an oversized reply is measured too: an id that
// would carry it past the frame is answered with a null id.
func TestTheFallbackErrorFitsTheFrame(t *testing.T) {
	id := `"` + string(bytes.Repeat([]byte("<"), 40)) + `"`
	h := handlerFunc(func(ctx context.Context, method string, _ json.RawMessage) (any, *Error) {
		if method == "limit" {
			ConnFrom(ctx).LimitFrames(150)
			return map[string]any{}, nil
		}
		return map[string]string{"x": string(bytes.Repeat([]byte("a"), 200))}, nil
	})
	replies := rawReplies(t, testInfo, h, helloV1, `{"jsonrpc":"2.0","id":2,"method":"limit"}`, `{"jsonrpc":"2.0","id":`+id+`,"method":"big"}`)
	if len(replies[2]) > 150 || !bytes.Contains(replies[2], []byte(`"id":null`)) {
		t.Errorf("fallback = %d bytes: %s", len(replies[2]), replies[2])
	}
}

// An id too long to answer within a lowered frame is refused at once.
func TestALongIDOnAnOptionalCallIsRefused(t *testing.T) {
	long := `{"jsonrpc":"2.0","id":"` + string(bytes.Repeat([]byte("<"), MaxOptionalID)) + `","method":"extra.ping","params":{}}`
	replies := rawReplies(t, extraInfo(true), &negotiatedHandler{}, helloOffer, long)
	if want := `{"jsonrpc":"2.0","id":null,"error":{"code":-32600,"message":"invalid request"}}`; string(replies[1]) != want {
		t.Errorf("long id = %s", replies[1])
	}
}

// A write stuck on a client that does not read holds the writer's lock;
// the read loop must still route calls, which asks what was negotiated.
func TestNegotiationIsReadWithoutWaitingForAStuckWrite(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	entered := make(chan string, 4)
	h := handlerFunc(func(ctx context.Context, method string, _ json.RawMessage) (any, *Error) {
		entered <- method
		ConnFrom(ctx).Negotiated("extra.v1")
		return map[string]any{}, nil
	})
	info := extraInfo(true)
	info.Optional[0].Methods = []string{"extra.ping", "extra.stop"}
	go Serve(context.Background(), server, server, h, info)
	WriteFrame(client, []byte(helloOffer))
	ReadFrame(client)
	// The reply to this call is never read, so its write blocks.
	WriteFrame(client, []byte(optionalCall))
	<-entered
	time.Sleep(50 * time.Millisecond)
	WriteFrame(client, []byte(`{"jsonrpc":"2.0","id":3,"method":"extra.stop","params":{}}`))
	select {
	case m := <-entered:
		if m != "extra.stop" {
			t.Fatal(m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a call waited for a stuck write before reaching its handler")
	}
}

// A stream that asked for a write stall ends when its client stops reading,
// instead of holding the writer forever.
func TestAWriteStallEndsAStreamWhoseClientStoppedReading(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	h := handlerFunc(func(ctx context.Context, method string, _ json.RawMessage) (any, *Error) {
		if !ConnFrom(ctx).SetWriteStall(50 * time.Millisecond) {
			t.Error("a net.Conn takes write deadlines")
		}
		return map[string]any{}, nil
	})
	done := make(chan error, 1)
	go func() { done <- Serve(context.Background(), server, server, h, extraInfo(true)) }()
	if err := WriteFrame(client, []byte(helloOffer)); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFrame(client); err != nil {
		t.Fatal(err)
	}
	if err := WriteFrame(client, []byte(optionalCall)); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Error("a stalled write ended the stream without an error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream outlived its stalled write")
	}
}

type handlerFunc func(ctx context.Context, method string, params json.RawMessage) (any, *Error)

func (f handlerFunc) Handle(ctx context.Context, method string, params json.RawMessage) (any, *Error) {
	return f(ctx, method, params)
}
