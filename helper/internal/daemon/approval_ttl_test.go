package daemon

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestApprovalTTLFromTestEnv(t *testing.T) {
	cases := []struct {
		name, value string
		want        time.Duration
		logged      bool
	}{
		{"unset", "", 0, false},
		{"seconds", "10s", 10 * time.Second, false},
		{"fraction", "1500ms", 1500 * time.Millisecond, false},
		{"not a duration", "ten", 0, true},
		{"bare number", "10", 0, true},
		{"zero", "0s", 0, true},
		{"negative", "-5s", 0, true},
		{"one second", "1s", time.Second, false},
		{"the normal lifetime", "10m", 10 * time.Minute, false},
		{"under a second", "500ms", 0, true},
		{"over the normal lifetime", "11m", 0, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var lines []string
			logf := func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) }
			getenv := func(k string) string {
				if k == approvalTTLTestEnv {
					return c.value
				}
				return ""
			}
			if got := approvalTTLFromEnv(getenv, logf); got != c.want {
				t.Errorf("ttl = %v, want %v", got, c.want)
			}
			if want := map[bool]int{true: 1, false: 0}[c.logged]; len(lines) != want {
				t.Errorf("log lines = %q, want logged=%v", lines, c.logged)
			}
			for _, l := range lines {
				if !strings.Contains(l, approvalTTLTestEnv) {
					t.Errorf("log line %q does not name the setting", l)
				}
			}
		})
	}
}
