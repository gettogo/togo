package daemon

import (
	"strings"
	"time"
)

// approvalTTLTestEnv, when set to a positive Go duration such as "10s", makes
// the approval store keep a request open for that long instead of
// approval.DefaultTTL. The end-to-end tests set it; nothing else does.
const approvalTTLTestEnv = "TOGO_TEST_APPROVAL_TTL"

// approvalTTLFromEnv reads approvalTTLTestEnv. It returns zero, which means
// the normal lifetime, when the variable is unset, and logs once and returns
// zero when it is not a positive duration.
func approvalTTLFromEnv(getenv func(string) string, logf func(string, ...any)) time.Duration {
	v := strings.TrimSpace(getenv(approvalTTLTestEnv))
	if v == "" {
		return 0
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		logf("ignoring %s=%q: not a positive duration such as 10s", approvalTTLTestEnv, v)
		return 0
	}
	return d
}
