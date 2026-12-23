package engine

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

type countingMapper struct {
	harness.Mapper
	n int
}

func (m *countingMapper) Name() string             { return "counting" }
func (m *countingMapper) State() map[string]string { return map[string]string{"working": "false"} }
func (m *countingMapper) Map(harness.Record) ([]harness.Item, []harness.Op) {
	m.n++
	return nil, nil
}

// The server's answer about a turn the stream lost comes late: a newer turn
// runs, or the stream was lost again since. It settles nothing then.
func TestALateAnswerSettlesNoNewerTurn(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		change func(s *sess)
		want   int
	}{
		"in time":           {func(*sess) {}, 1},
		"a newer turn runs": {func(s *sess) { s.said = saidTurn{seen: "turn-c"} }, 0},
		"a newer turn is lost": {func(s *sess) {
			s.said = saidTurn{seen: "turn-c", adrift: true}
			s.drifts++
		}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			const id = "s_streamlatr"
			e := streamEngine(t, id)
			s := e.track(fakeInfo(id))
			m := &countingMapper{}
			s.mu.Lock()
			s.conv, s.drifts, s.said = "main", 1, saidTurn{seen: "turn-b", adrift: true}
			s.mappers = map[string]harness.Mapper{"fake.events": m}
			s.mu.Unlock()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				s.mu.Lock()
				tt.change(s)
				s.mu.Unlock()
				_, _ = w.Write([]byte(`{"data":{"id":"main"}}`))
			}))
			defer srv.Close()
			s.env.Endpoint = srv.URL
			ad := *s.ad.Adapter
			feed := ad.Feeds["events"]
			history := *feed.History
			history.Settle = &spec.HistorySettle{Path: "/session/{{.conversation}}", Items: ".data", As: "session.info"}
			feed.History = &history
			ad.Feeds = map[string]spec.Feed{"events": feed}
			own := *s.ad
			own.Adapter = &ad
			s.ad = &own
			e.settleAdrift(s, "fake.events", "events", "main", 1)
			if m.n != tt.want {
				t.Errorf("the mapper was given %d answers, want %d", m.n, tt.want)
			}
		})
	}
}
