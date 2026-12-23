package engine

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source/httpsrc"
	"github.com/gettogo/togo/helper/internal/session"
)

func TestOpenCodeHTTPAnswer(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		doubt  bool
	}{
		{"refused", http.StatusBadRequest, false},
		{"correctable", http.StatusUnprocessableEntity, false},
		{"lost response", 0, true},
		{"server error", http.StatusInternalServerError, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ap := approval.New(approval.Config{Tmux: quietTmux{}, Pub: quietPub{}, Path: filepath.Join(t.TempDir(), "approvals.json")})
			defer ap.Flush()
			e := New(Config{Approvals: ap, Marker: &fakeMarker{}})
			defer e.Stop()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s := newSess(ctx, cancel, e, session.Session{ID: "s_httpanswer"})
			s.ad, s.gateOK = e.adapters["opencode2"], true
			s.mission = newMission(s.missionCaps())
			s.once.Do(func() {}) // use the real action without starting a feed
			e.sessions[s.id] = s

			it := question("frm_a~ses_1", asked, false)
			it.Question.UnrecordedTime = true
			r := memoryRig{id: s.id, target: it.ID, e: e, s: s}
			var posts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != "POST" || req.URL.Path != "/api/session/ses_1/form/frm_a/reply" {
					t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
				}
				if !ap.QuestionInDoubt(s.id, questionIdentity(it)) {
					t.Error("POST before saving the question")
				}
				if posts.Add(1) > 1 {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				// A refresh while the mark is live must not freeze a refused answer.
				r.publish(it)
				if tc.status == 0 {
					panic(http.ErrAbortHandler)
				}
				w.WriteHeader(tc.status)
			}))
			defer server.Close()
			s.env.Endpoint = server.URL
			r.publish(it)
			offer := func() string {
				s.mu.Lock()
				defer s.mu.Unlock()
				return s.needs.asked[it.ID]
			}
			waitFor(t, func() bool { return offer() != "" })
			first := offer()
			defer ap.CloseGone(first, "")
			if got := r.answer(t); got.Result != harness.ResultFailed || (got.Reason == harness.ReasonDoubt) != tc.doubt || !tc.doubt && got.Reason != harness.ReasonNotSent {
				t.Fatalf("first answer: %+v", got)
			}
			if ap.QuestionInDoubt(s.id, questionIdentity(it)) != tc.doubt {
				t.Fatal("wrong durable state")
			}
			got, ok := e.log.Get(s.id, it.ID)
			if !ok || got.Question == nil || (got.Question.Answerable != nil && !*got.Question.Answerable) != tc.doubt {
				t.Fatalf("chat after POST: %+v", got.Question)
			}
			if !tc.doubt {
				applied(t, r.answer(t))
				if posts.Load() != 2 {
					t.Fatal("could not correct a refused answer")
				}
				return
			}
			waitFor(t, func() bool { return offer() != "" && offer() != first })
			defer ap.CloseGone(offer(), "")
			waitFor(t, func() bool { return len(ap.Pending(s.id)) == 1 })
			if a := ap.Pending(s.id)[0]; len(a.Options) != 0 || a.AllowText || a.RequestID == first {
				t.Fatal("the pending offer still lets the phone answer")
			}
			if next := r.answer(t); next.Reason != harness.ReasonDoubt || posts.Load() != 1 {
				t.Fatalf("retry: %+v, posts %d", next, posts.Load())
			}
		})
	}
}

func TestOpenCodeHTTPBeforeWrite(t *testing.T) {
	if !openCodeRejected(&net.OpError{Op: "dial"}) || !openCodeRejected(httpsrc.ErrBadPath) ||
		openCodeRejected(&net.OpError{Op: "write"}) || openCodeRejected(context.DeadlineExceeded) {
		t.Fatal("only definite pre-send failures permit a retry")
	}
}
