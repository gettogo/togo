package httpsrc

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
)

func TestMessagesEnd(t *testing.T) {
	for _, tt := range []struct {
		v2   bool
		file string
	}{
		{false, "v1/opencode-1.18.35-messages.json"},
		{true, "v2/2.2.5-main-messages.json"},
	} {
		t.Run(tt.file, func(t *testing.T) {
			b, err := os.ReadFile("../../adapters/opencode/testdata/" + tt.file)
			if err != nil {
				t.Fatal(err)
			}
			var page struct{ Data []json.RawMessage }
			var pair [2]string
			sid := "ses_main"
			if tt.v2 {
				err = json.Unmarshal(b, &page)
			} else {
				err = json.Unmarshal(b, &page.Data)
			}
			if err != nil || len(page.Data) < 2 {
				t.Fatal("bad fixture")
			}
			for i := range pair {
				var row struct {
					ID   string
					Info struct{ ID, SessionID string }
				}
				if err := json.Unmarshal(page.Data[i], &row); err != nil {
					t.Fatal(err)
				}
				if tt.v2 {
					pair[1-i] = row.ID
				} else {
					pair[i] = row.Info.ID
					sid = row.Info.SessionID
				}
			}
			var advance atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path := "/session/" + sid + "/message"
				if tt.v2 {
					path = "/api" + path
				}
				if r.Method != "GET" || r.URL.Path != path || r.URL.Query().Get("limit") != "1" || tt.v2 && r.URL.Query().Get("order") != "desc" {
					t.Errorf("wrong route %s", r.URL)
				}
				i := 0
				if advance.Load() {
					i = 1
				}
				var out any = page.Data[i : i+1]
				if tt.v2 {
					out = map[string]any{"data": page.Data[1-i : 2-i]}
				}
				json.NewEncoder(w).Encode(out)
			}))
			defer srv.Close()
			for i, want := range pair {
				advance.Store(i == 1)
				got, err := MessagesEnd(t.Context(), envFor(srv), sid, tt.v2)
				if err != nil || got != want || got == "" {
					t.Fatalf("got %q %v want %q", got, err, want)
				}
			}
		})
	}
}
