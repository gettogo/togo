package httpsrc

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
)

func TestOpenCodeIntake(t *testing.T) {
	const text = "Reply with exactly ACK_ONE and nothing else."
	read := func(which string) string {
		raw, err := os.ReadFile("../../adapters/opencode/testdata/evidence/prompt-" + which + "/messages.json")
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	accepted := read("accepted")
	const old = "msg_000000000102a1b2c3d4e5f601"
	const id = "msg_000000000103a1b2c3d4e5f601"
	const one = `{"id":"new","type":"user","text":"yes","time":{"created":1001}}`
	const other = `{"id":"other","type":"user","text":"no","time":{"created":1002}}`
	const first = `{"data":[` + one + `]}`
	const older = `{"data":[{"id":"cut","type":"idle"}]}`
	end := func(cursor string) source.End {
		return source.End{Feed: "events", Conversation: "chat", Cursor: source.Cursor{Native: cursor}, Empty: cursor == ""}
	}
	launch := source.End{Feed: "events", Empty: true, MissingAt: time.UnixMilli(1000)}
	for _, tc := range []struct {
		name, body, more, text string
		mark                   source.End
		want                   string
		err                    error
	}{
		{"accepted", accepted, "", text, end(old), id, nil},
		{"sealed by another user", read("negative"), "", "Reply with exactly NEG_ONE and nothing else.", end("msg_000000000302d4c3b2a1f6e503"), "", source.ErrNoEnd},
		{"same text before cut", accepted, "", text, end(id), "", source.ErrPromptPending},
		{"compacted", accepted, "", text, end("absent"), "", source.ErrNoEnd},
		{"different chat", first, "", "yes", source.End{Conversation: "other", Empty: true, Feed: "events"}, "", source.ErrNoEnd},
		{"missing history", `{}`, "", "yes", launch, "", source.ErrNoEnd},
		{"empty", `{"data":[]}`, "", "yes", launch, "", source.ErrPromptPending},
		{"fresh", first, "", "yes", launch, "new", nil},
		{"neighbors across pages", `{"data":[` + other + "," + one + `],"cursor":{"next":"a+b"}}`, `{"data":[` + strings.Replace(other, "other", "another", 1) + `,{"id":"cut","type":"idle"}]}`, "yes", end("cut"), "new", nil},
		{"old first", strings.Replace(first, "1001", "999", 1), "", "yes", launch, "", source.ErrNoEnd},
		{"twice", `{"data":[` + one + "," + strings.Replace(one, "new", "other", 1) + `]}`, "", "yes", launch, "", source.ErrNoEnd},
		{"same id", `{"data":[` + one + "," + one + `]}`, "", "yes", launch, "", source.ErrNoEnd},
		{"changed", first, "", "YES", launch, "", source.ErrNoEnd},
		{"older page", `{"data":[` + one + `],"cursor":{"next":"a+b"}}`, older, "yes", end("cut"), "new", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/api/session/chat/message" {
					t.Error("unexpected request")
				}
				q := r.URL.Query()
				switch {
				case q.Get("order") == "desc" && !q.Has("cursor"):
					fmt.Fprint(w, tc.body)
				case tc.more != "" && q.Get("cursor") == "a+b" && !q.Has("order"):
					fmt.Fprint(w, tc.more)
				default:
					t.Error("unexpected query")
				}
			}))
			defer server.Close()
			got, err := OpenCodeIntake(t.Context(), harness.Env{Endpoint: server.URL}, "chat", tc.mark, tc.text)
			if !errors.Is(err, tc.err) || got.ID != tc.want || err == nil && (got.Native != "chat" || got.Position != 1) {
				t.Fatal(got, err)
			}
		})
	}
}
