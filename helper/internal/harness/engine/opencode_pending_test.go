package engine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
)

func TestOpenCodePendingNeedsALiveStreamAndAnExactOwner(t *testing.T) {
	e, s := endSession(t, "opencode2", "events")
	s.e = e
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
	read := func() []json.RawMessage {
		records, _ := s.pendingOpenCode(t.Context(), "events", "ses_a", openCodeLists)
		return records
	}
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

// The workspace treats a known empty set lasting longer than its close
// grace as a cancellation. A stream or pending read can take longer.
func TestWaitingDoesNotCloseOpenCodeFormsDuringRestore(t *testing.T) {
	s, _ := formRouteSession(t, "opencode2", question("frm_1~ses_1", asked, false), nil)
	s.needs.open = nil
	s.histGate.waiting = &pastRead{feed: "events"}
	if _, known := s.e.Waiting(s.id); known {
		t.Fatal("reported no forms before the stream connected")
	}
	s.histGate.waiting = nil
	s.histGate.early = true
	if _, known := s.e.Waiting(s.id); known {
		t.Fatal("reported no forms after a refused stream dial")
	}
	s.histGate.early = false
	s.held = &heldRecords{feed: "events"}
	if _, known := s.e.Waiting(s.id); known {
		t.Fatal("reported no forms before pending lists loaded")
	}
	s.held = nil
	if w, known := s.e.Waiting(s.id); !known || len(w.Requests) != 0 {
		t.Fatal("did not report the empty set after restoration")
	}
}

func TestOnlyACompleteOpenCodeListCanSettleAnInterruptedPhoneAnswer(t *testing.T) {
	for _, tc := range []struct{ target, route string }{{"frm_1~ses_1", "form"}, {"per_1~ses_1", "permission"}} {
		t.Run(tc.route, func(t *testing.T) {
			cfg := approval.Config{Path: filepath.Join(t.TempDir(), "approvals.json")}
			first := approval.New(cfg)
			defer first.Flush()
			it := question(tc.target, asked, false)
			it.Question.UnrecordedTime = true
			key := questionIdentity(it)
			s, _ := formRouteSession(t, "opencode2", it, nil)
			ctx := approval.ForQuestion(t.Context(), key, nil)
			if _, err := first.BeginHTTPAnswer(ctx, s.id, openCodeScope(tc.target)); err != nil {
				t.Fatal(err)
			}
			next := approval.New(cfg)
			defer next.Flush()
			s.e.cfg.Approvals = next
			s.feeds = map[string]*feedRun{"events": {opened: true}}
			s.held = &heldRecords{feed: "events"}
			var cleared atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/session/ses_1/"+tc.route && !cleared.Load() {
					fmt.Fprint(w, `{"data":[{}]}`)
					return
				}
				fmt.Fprint(w, `{"data":[]}`)
			}))
			defer server.Close()
			s.env.Endpoint = server.URL
			s.pendingOpenCode(t.Context(), "events", "ses_1", openCodeLists)
			res, err := s.e.answerLocked(t.Context(), s, harness.ActionRequest{
				Session: s.id, Action: harness.ActionAnswer, Target: tc.target,
				Args: map[string]json.RawMessage{"answers": json.RawMessage(`{"a":["y"]}`)},
			})
			if err != nil || res.Reason != harness.ReasonDoubt {
				t.Fatalf("after malformed or unrelated list: %+v, %v", res, err)
			}
			cleared.Store(true)
			s.pendingOpenCode(t.Context(), "events", "ses_1", openCodeLists)
			if next.QuestionInDoubt(s.id, key) {
				t.Fatal("form or permission gone but still in doubt")
			}
		})
	}
}
