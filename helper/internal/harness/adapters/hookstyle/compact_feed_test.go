package hookstyle_test

import (
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/copilot"
	"github.com/gettogo/togo/helper/internal/harness/adapters/cursor"
	"github.com/gettogo/togo/helper/internal/harness/adapters/droid"
	"github.com/gettogo/togo/helper/internal/harness/adapters/hookstyle"
	"github.com/gettogo/togo/helper/internal/harness/spec"
	"github.com/gettogo/togo/helper/internal/local"
)

// The feed drops events its adapter file does not list, so the before-event
// that draws the compaction notice must reach the feed under a listed name.
func TestPreCompactReachesTheFeed(t *testing.T) {
	for _, c := range []struct {
		agent, event, payload string
		file                  []byte
	}{
		{"droid", "PreCompact", `{"session_id":"s1","trigger":"auto"}`, droid.AdapterFile()},
		{"copilot", "preCompact", `{"sessionId":"s1","trigger":"auto"}`, copilot.AdapterFile()},
		{"cursor", "preCompact", `{"conversation_id":"s1","trigger":"auto"}`, cursor.AdapterFile()},
	} {
		d, _ := hookstyle.For(c.agent)
		fwd, err := hookstyle.Reduce(d, c.event, []byte(c.payload), nil)
		if err != nil {
			t.Fatalf("%s: %v", c.agent, err)
		}
		if fwd.Event != local.EventHarness {
			t.Errorf("%s: forwarded as %q", c.agent, fwd.Event)
		}
		a, err := spec.Parse(c.file)
		if err != nil {
			t.Fatal(err)
		}
		if canon := d.Canonical(c.event); canon != fwd.Hook || !slices.Contains(a.Feeds["hooks"].Hook.Events, fwd.Hook) {
			t.Errorf("%s: %s is not forwarded under the registered name", c.agent, canon)
		}
		factory, ok := harness.LookupMapper(a.Feeds["hooks"].Mapper)
		if !ok {
			t.Fatalf("%s: missing hook mapper", c.agent)
		}
		m := factory(harness.Env{SessionID: "s_" + c.agent})
		items, _ := m.Map(harness.Record{Source: "hooks", At: time.Unix(100, 0), Data: fwd.Payload})
		if len(items) != 1 || items[0].Notice == nil || items[0].Notice.Code != harness.NoticeCompacted {
			t.Errorf("%s: forwarded pre-compaction hook did not draw one notice", c.agent)
		}
	}
}
