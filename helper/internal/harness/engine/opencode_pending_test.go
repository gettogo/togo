package engine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

func TestOpenCodePendingNeedsALiveStreamAndAnExactOwner(t *testing.T) {
	_, s := endSession(t, "opencode2", "events")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/api/session/ses_a/form":
			fmt.Fprint(w, `{"data":[
				{"id":"frm_other","sessionID":"ses_b"},
				{"id":"frm_global","sessionID":"global"},
				{"id":"frm_mixed~ses_b","sessionID":"ses_a"},
				{"id":"frm_","sessionID":"ses_a"},
				{"id":"per_other","sessionID":"ses_a"},
				{"id":"frm_own","sessionID":"ses_a"}
			]}`)
		case "/api/session/ses_a/permission":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	s.env.Endpoint = server.URL
	s.held = &heldRecords{feed: "events"}
	read := func() []json.RawMessage { return s.pendingOpenCode(t.Context(), "events", "ses_a") }
	if got := read(); len(got) != 0 || calls.Load() != 0 {
		t.Fatal("read pending questions before listening for cancellations")
	}
	s.feeds["events"].opened = true
	got := read()
	if len(got) != 1 || calls.Load() != 2 {
		t.Fatalf("got %s after %d calls", got, calls.Load())
	}
	var event struct {
		Type string
		Data struct{ Form struct{ ID string } }
	}
	if err := json.Unmarshal(got[0], &event); err != nil || event.Type != "form.created" || event.Data.Form.ID != "frm_own" {
		t.Fatal(string(got[0]), err)
	}
}

// After the stream records a reply, a second tap is an answered question.
// A target retired without a reply is instead a changed question.
func TestOpenCodeClosedQuestionKeepsItsAnswerReason(t *testing.T) {
	for _, answered := range []bool{true, false} {
		const target = "frm_1~ses_1"
		s, _ := formRouteSession(t, "opencode2", question(target, asked, answered), nil)
		delete(s.needs.open, target)
		res, err := s.e.answerLocked(t.Context(), s, harness.ActionRequest{
			Session: s.id, Action: harness.ActionAnswer, Target: target,
			Args: map[string]json.RawMessage{"answers": json.RawMessage(`{"a":["y"]}`)},
		})
		want := harness.ReasonChanged
		if answered {
			want = harness.ReasonAnswered
		}
		if err != nil || res.Result != harness.ResultFailed || res.Reason != want {
			t.Fatalf("answered=%v: got %+v, %v, want %s", answered, res, err, want)
		}
	}
}
