package approval

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
)

func TestSnapshotDropsOldNotificationsBeforeDoubts(t *testing.T) {
	s := New(Config{Pub: &fakePub{}})
	row := func(id string, age time.Duration, doubt bool) persistOf {
		return persistOf{Approval: wire.Approval{RequestID: id, CreatedAt: fixedClock().Add(-age)}, Command: strings.Repeat("<&>", 200), Doubt: doubt}
	}
	marked := row("answered", 4*time.Hour, true)
	newest := row("new", 0, false)
	out := persisted{V: persistVersion, Approvals: []persistOf{marked, newest}, Questions: []questionMark{{Session: typedSession, Digest: digestOf("question")}}}
	full, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	out.Approvals = []persistOf{row("older", time.Hour, false), newest, row("oldest", 2*time.Hour, false), marked}
	check := func(limit int, ids ...string) {
		t.Helper()
		b, ok := s.fitSnapshot(out, limit)
		var kept persisted
		if !ok || len(b) > limit || json.Unmarshal(b, &kept) != nil || !slices.Equal(kept.Questions, out.Questions) {
			t.Fatal("lost a mark or exceeded the limit")
		}
		var got []string
		for _, p := range kept.Approvals {
			got = append(got, p.Approval.RequestID)
		}
		if !slices.Equal(got, ids) {
			t.Fatalf("kept %v, want %v", got, ids)
		}
	}
	check(len(full), "answered", "new")
	check(len(full)-1, "answered")
	if _, ok := s.fitSnapshot(out, len(full)/3); ok {
		t.Fatal("a doubt was evicted")
	}
	for i := range persistMax {
		out.Approvals = append(out.Approvals, row(fmt.Sprint(i), time.Minute, false))
	}
	b, ok := s.fitSnapshot(out, persistBytes)
	var kept persisted
	if !ok || json.Unmarshal(b, &kept) != nil || len(kept.Approvals) != persistMax || !kept.Approvals[0].Doubt || kept.Approvals[1].Approval.RequestID != "new" {
		t.Fatal("count limit lost a doubt or preferred an older notification")
	}
}
