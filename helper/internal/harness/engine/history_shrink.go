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
func (e *Engine) fetchShrinking(s *sess, fetch func(string, int) (any, int, error), path string, start int) (answer any, size int, used string, shrunk bool, err error) {
	answer, size, err = fetch(path, httpsrc.MaxBody)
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
		answer, size, err = fetch(next, httpsrc.MaxBody)
		used, shrunk = next, true
	}
	if err != nil && errors.Is(err, httpsrc.ErrTooLarge) {
		// Not even the smallest page fits: one message of it is large. The
		// page is read with the larger bound a history may take in all, and
		// the records over historyRecordMax are left out by the caller.
		answer, size, err = fetch(used, historyBytesMax)
		shrunk = true
	}
	if err == nil {
		e.cfg.Logf("harness: %s: the conversation's messages passed the read limit; the newest %d at a time are read", s.ad.Adapter.Adapter, limit)
	}
	return answer, size, used, shrunk, err
}

// historyRecordMax is the most one record of a history may hold. A longer
// one (a tool output of megabytes) is left out of the chat's past.
const historyRecordMax = 1 << 20

// pathLimit is the limit parameter of path, zero when it has none.
func pathLimit(path string) int {
	u, err := url.Parse(path)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(u.Query().Get("limit"))
	return max(n, 0)
}
