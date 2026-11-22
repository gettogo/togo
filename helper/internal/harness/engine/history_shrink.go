package engine

import (
	"errors"
	"net/url"
	"strconv"

	"github.com/gettogo/togo/helper/internal/harness/source/httpsrc"
)

// An answer that is too large is asked again with half the limit, at most
// historyShrinks times and down to historyFloor.
const (
	historyShrinks = 6
	historyFloor   = 5
)

// fetchShrinking reads path. When the answer passes what one read takes, it
// reads again with half the limit, and returns the path that gave the
// answer. start is the limit the route was first asked for; with none (zero)
// or no limit in the path, the first failure is the result.
func (e *Engine) fetchShrinking(s *sess, fetch func(string) (any, int, error), path string, start int) (answer any, size int, used string, shrunk bool, err error) {
	answer, size, err = fetch(path)
	used = path
	if err == nil || start <= 0 || !errors.Is(err, httpsrc.ErrTooLarge) {
		return answer, size, used, false, err
	}
	limit := start
	if l := pathLimit(path); l > 0 {
		limit = min(limit, l)
	}
	for try := 0; try < historyShrinks && err != nil && errors.Is(err, httpsrc.ErrTooLarge) && limit/2 >= historyFloor; try++ {
		limit /= 2
		next, ok := withLimit(path, limit)
		if !ok {
			break
		}
		answer, size, err = fetch(next)
		used, shrunk = next, true
	}
	if err == nil {
		e.cfg.Logf("harness: %s: the conversation's messages passed the read limit; the newest %d at a time are read", s.ad.Adapter.Adapter, limit)
	}
	return answer, size, used, shrunk, err
}

// pathLimit is the limit parameter of path, zero when it has none.
func pathLimit(path string) int {
	u, err := url.Parse(path)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(u.Query().Get("limit"))
	return max(n, 0)
}
