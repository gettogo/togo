package wire

import (
	"bytes"
	"encoding/json"
	"os"

	"testing"

	"github.com/gettogo/togo/helper/internal/rpc"
)

func TestWorkspaceLegacyHelloBytes(t *testing.T) {
	raw, err := os.ReadFile("../../../protocol/v1/fixtures/hello.json")
	if err != nil {
		t.Fatal(err)
	}
	var pair struct{ Request, Response json.RawMessage }
	if err = json.Unmarshal(raw, &pair); err != nil {
		t.Fatal(err)
	}
	var in, out, want bytes.Buffer
	if err = rpc.WriteFrame(&in, pair.Request); err != nil {
		t.Fatal(err)
	}
	info := rpc.HelperInfo{Version: "0.0.0-test", OS: "<any>", Arch: "<any>", Hostname: "testhost", Capabilities: []string{"session.v1", "agents.v1", "fs.v1", "capture.v1"}}
	if err = rpc.Serve(t.Context(), &in, &out, nil, info); err != nil {
		t.Fatal(err)
	}
	got, err := rpc.ReadFrame(&out)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Compact(&want, pair.Response); err != nil {
		t.Fatal(err)
	}
	// The fixture placeholders contain angle brackets. Go escapes them on the wire.
	var encoded bytes.Buffer
	json.HTMLEscape(&encoded, want.Bytes())
	if !bytes.Equal(got, encoded.Bytes()) || out.Len() != 0 {
		t.Fatalf("legacy hello changed: %s", got)
	}
}

func TestWorkspaceConflictsNeedNegotiation(t *testing.T) {
	for _, reason := range []string{"cursor_expired", "page_expired", "epoch_changed", "command_id_reused"} {
		if WorkspaceConflictReason(false, reason) || !WorkspaceConflictReason(true, reason) {
			t.Fatal(reason)
		}
	}
	if WorkspaceConflictReason(true, "busy") {
		t.Fatal("a legacy conflict is not a workspace-only reason")
	}
}
