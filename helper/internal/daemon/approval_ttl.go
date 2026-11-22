package daemon

import (
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
)

// approvalTTLTestEnv, when set to a Go duration such as "10s", makes the
// approval store keep a request open for that long instead of
// approval.DefaultTTL. The end-to-end tests set it; nothing else does. Only a
// value from one second up to the normal lifetime is taken: a shorter one
// would renew a request still on screen without pause, a longer one would
// keep a request answerable longer than any released helper does.
const approvalTTLTestEnv = "TOGO_TEST_APPROVAL_TTL"

// approvalTTLFromEnv reads approvalTTLTestEnv. It returns zero, which means
// the normal lifetime, when the variable is unset, and logs once and returns
// zero when it is not a duration in that range.
func approvalTTLFromEnv(getenv func(string) string, logf func(string, ...any)) time.Duration {
	v := strings.TrimSpace(getenv(approvalTTLTestEnv))
	if v == "" {
		return 0
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < time.Second || d > approval.DefaultTTL {
		logf("ignoring %s=%q: not a duration from 1s to %s", approvalTTLTestEnv, v, approval.DefaultTTL)
		return 0
	}
	return d
}
