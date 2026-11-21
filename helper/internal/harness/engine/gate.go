package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// gateTimeout bounds one version probe.
const gateTimeout = 5 * time.Second

// gate runs an adapter's version command once per binary path and mtime.
type gate struct {
	mu    sync.Mutex
	cache map[string]gateResult
}

type gateResult struct {
	version string
	ok      bool
	reason  string
	// newer is a version past the range's upper bound but in the same major
	// version: a release the adapter was not checked against. Harnesses
	// ship often and mostly stay compatible, so the adapter still serves it.
	newer bool
	// major is a refusal for a newer major version alone: an adapter with
	// a format check serves it for as long as the session's file passes.
	major bool
	// transient is a failure to run the version command (a timeout under
	// load, a PATH not yet read from the login shell) rather than an answer:
	// it is not cached and the session asks again.
	transient bool
	// err is why the version command failed, for the log only.
	err error
}

// check returns the harness version and whether the adapter serves it.
func (g *gate) check(ctx context.Context, a *adapter, env harness.Env) gateResult {
	argv := a.Harness.Version
	if len(argv) == 0 {
		return gateResult{ok: true}
	}
	prog, err := source.LookPath(argv[0], env.Vars[source.VarPath])
	if err != nil {
		return gateResult{reason: "the harness program is not installed"}
	}
	key := prog
	if st, err := os.Stat(prog); err == nil {
		key += "@" + st.ModTime().String()
	}
	// Adapters for different versions of one program judge the same
	// output against different ranges.
	key += "|" + a.Harness.Pattern + "|" + a.Harness.Range
	g.mu.Lock()
	if r, ok := g.cache[key]; ok {
		g.mu.Unlock()
		return r
	}
	g.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, gateTimeout)
	defer cancel()
	out, err := source.RunStderr(ctx, append([]string{prog}, argv[1:]...), env, a.Harness.Stderr == spec.StderrMerge)
	r := gateResult{}
	switch {
	case err != nil:
		r.reason, r.transient, r.err = "the version command failed", true, err
	default:
		r = judgeVersion(string(out), a.Harness.Pattern, a.Harness.Range)
	}
	if !r.transient {
		g.mu.Lock()
		if g.cache == nil {
			g.cache = map[string]gateResult{}
		}
		g.cache[key] = r
		g.mu.Unlock()
	}
	return r
}

func judgeVersion(out, pattern, rng string) gateResult {
	v := strings.TrimSpace(out)
	if pattern != "" {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return gateResult{reason: "bad version pattern"}
		}
		m := re.FindStringSubmatch(v)
		if len(m) < 2 {
			return gateResult{reason: "the version was not recognised"}
		}
		v = m[1]
	}
	if rng == "" {
		return gateResult{version: v, ok: true}
	}
	cs, err := parseRange(rng)
	if err != nil {
		return gateResult{version: v, reason: "bad version range"}
	}
	ver, err := parseVersion(v)
	if err != nil {
		return gateResult{version: v, reason: "the version was not recognised"}
	}
	// A lower bound always holds: older releases are known not to fit. An
	// upper bound is how far the adapter was checked. Past it but still in
	// the major version the range starts in, the harness is served anyway.
	// A new major version is not: OpenCode 2 dropped a launch flag 1.x
	// needed, and every session started with it exited at once.
	newer := false
	for _, c := range cs {
		if c.holds(ver) {
			continue
		}
		if !c.upper() {
			return gateResult{version: v, reason: "version " + v + " is older than this adapter supports (" + rng + ")"}
		}
		if !sameMajor(ver, cs) {
			return gateResult{version: v, major: true, reason: "version " + v + " is a newer major version than this adapter supports (" + rng + ")"}
		}
		newer = true
	}
	return gateResult{version: v, ok: true, newer: newer}
}

type constraint struct {
	op  string
	ver []int
}

// sameMajor reports whether v is in the major version a range starts in.
func sameMajor(v []int, cs []constraint) bool {
	for _, c := range cs {
		if !c.upper() {
			return len(v) > 0 && len(c.ver) > 0 && v[0] == c.ver[0]
		}
	}
	return false
}

// upper reports a constraint that bounds the version from above.
func (c constraint) upper() bool { return c.op == "<" || c.op == "<=" }

func (c constraint) holds(v []int) bool {
	cmp := compareVersions(v, c.ver)
	switch c.op {
	case ">=":
		return cmp >= 0
	case ">":
		return cmp > 0
	case "<=":
		return cmp <= 0
	case "<":
		return cmp < 0
	}
	return cmp == 0
}

// parseRange reads space-separated constraints such as ">=2.1.250 <3".
func parseRange(s string) ([]constraint, error) {
	var out []constraint
	for _, f := range strings.Fields(s) {
		op := ""
		for _, p := range []string{">=", "<=", ">", "<", "="} {
			if strings.HasPrefix(f, p) {
				op = p
				break
			}
		}
		if op == "" {
			return nil, fmt.Errorf("constraint %q has no operator", f)
		}
		v, err := parseVersion(strings.TrimPrefix(f, op))
		if err != nil {
			return nil, err
		}
		out = append(out, constraint{op: op, ver: v})
	}
	if len(out) == 0 {
		return nil, errors.New("empty range")
	}
	return out, nil
}

// parseVersion reads dotted numbers; a pre-release or build suffix on the
// last part is ignored.
func parseVersion(s string) ([]int, error) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if i := strings.IndexAny(s, "-+ "); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("version %q is not dotted numbers", s)
		}
		out = append(out, n)
	}
	return out, nil
}

func compareVersions(a, b []int) int {
	for i := 0; i < max(len(a), len(b)); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}
