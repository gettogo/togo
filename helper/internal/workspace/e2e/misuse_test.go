// Wire-level misuse against the real helper: oversized frames, malformed
// JSON, duplicate ids and requests out of the order the stream requires.
// Each case starts its own serve over an empty home; the stream-killing
// cases prove the helper stops without replying instead of hanging or
// answering late.
package e2e

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/rpc"
)

const listFrame = `{"jsonrpc":"2.0","id":5,"method":"agents.list","params":{}}`

func TestCallBeforeHello(t *testing.T) {
	h := startHelper(t)
	h.send(t, listFrame)
	h.wantError(t, rpc.CodeNotReady, "5")
	h.hello(t)
	h.send(t, listFrame)
	h.wantResult(t, "5")
}

func TestGarbageFrame(t *testing.T) {
	h := startHelper(t)
	h.hello(t)
	h.send(t, `{"jsonrpc":"2.0","id":6,"method":"agents.list`)
	h.wantError(t, rpc.CodeParse, "null")
	h.send(t, listFrame)
	h.wantResult(t, "5")
}

func TestWrongJSONRPCField(t *testing.T) {
	h := startHelper(t)
	h.hello(t)
	h.send(t, `{"jsonrpc":"1.0","id":7,"method":"agents.list","params":{}}`)
	h.wantError(t, rpc.CodeInvalidRequest, "null")
	h.send(t, listFrame)
	h.wantResult(t, "5")
}

func TestMissingMethod(t *testing.T) {
	h := startHelper(t)
	h.hello(t)
	h.send(t, `{"jsonrpc":"2.0","id":8,"params":{}}`)
	h.wantError(t, rpc.CodeInvalidRequest, "null")
	h.send(t, listFrame)
	h.wantResult(t, "5")
}

func TestBadIDType(t *testing.T) {
	h := startHelper(t)
	h.hello(t)
	h.send(t, `{"jsonrpc":"2.0","id":{},"method":"agents.list","params":{}}`)
	h.wantError(t, rpc.CodeInvalidRequest, "null")
	h.send(t, listFrame)
	h.wantResult(t, "5")
}

func TestUnknownMethod(t *testing.T) {
	h := startHelper(t)
	h.hello(t)
	h.send(t, `{"jsonrpc":"2.0","id":9,"method":"agents.no_such","params":{}}`)
	h.wantError(t, rpc.CodeMethodNotFound, "9")
	h.send(t, listFrame)
	h.wantResult(t, "5")
}

func TestHelloUnsupportedProtocol(t *testing.T) {
	h := startHelper(t)
	h.send(t, `{"jsonrpc":"2.0","id":1,"method":"hello","params":{"protocol":99}}`)
	h.wantError(t, rpc.CodeUnsupportedVersion, "1")
	// A failed hello keeps the stream shut.
	h.send(t, listFrame)
	h.wantError(t, rpc.CodeNotReady, "5")
	h.send(t, `{"jsonrpc":"2.0","id":1,"method":"hello","params":{"protocol":1}}`)
	h.wantResult(t, "1")
	h.send(t, listFrame)
	h.wantResult(t, "5")
}

func TestNotificationAwaitsNoReply(t *testing.T) {
	h := startHelper(t)
	h.hello(t)
	// A call with no id is a notification: the stream must not answer it.
	h.send(t, `{"jsonrpc":"2.0","method":"agents.list","params":{}}`)
	h.send(t, listFrame)
	h.wantResult(t, "5")
	h.expectSilence(t, 2*time.Second)
}

func TestDuplicateIDsGetTwoAnswers(t *testing.T) {
	h := startHelper(t)
	h.hello(t)
	h.send(t, listFrame)
	h.send(t, listFrame)
	h.wantResult(t, "5")
	h.wantResult(t, "5")
}

func TestOversizedFrameStopsWithoutReply(t *testing.T) {
	h := startHelper(t)
	h.hello(t)
	h.sendHeader(t, rpc.MaxFrame+1, []byte(`{"jsonrpc":"2.0","id":6,"method":"agents.list","params":{}}`))
	// Nothing is answered for it or for anything sent after it: the stream
	// is unframed, so the helper stops.
	h.send(t, listFrame)
	h.eof(t)
	if !h.waitExit() {
		t.Fatal("helper kept serving after an oversized frame")
	}
}

func TestTruncatedFrameStopsWithoutReply(t *testing.T) {
	h := startHelper(t)
	h.hello(t)
	h.sendHeader(t, 4096, []byte(`{"jsonrpc":"2.0"`))
	// The declared body never arrives: only the client ending the stream
	// turns the missing bytes into a truncation the helper can see.
	h.closeIn()
	h.eof(t)
	if !h.waitExit() {
		t.Fatal("helper kept serving after a truncated frame")
	}
}
