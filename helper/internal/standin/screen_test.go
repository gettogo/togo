package standin

import (
	"regexp"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/harness/adapters/omp"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// ompInput is the adapter's own input pattern, so the screen is held to what
// the helper reads, not to a copy of it.
func ompInput(t *testing.T) *regexp.Regexp {
	t.Helper()
	a, err := spec.Parse(omp.AdapterFile())
	if err != nil || a.Input == nil {
		t.Fatalf("omp adapter input: %v", err)
	}
	return regexp.MustCompile(a.Input.Line)
}

// readInput finds the input line the way the engine does: the last row the
// pattern matches, trailing spaces dropped, capture group 1 the text.
func readInput(re *regexp.Regexp, rows []string) (text string, found bool) {
	for i := len(rows) - 1; i >= 0; i-- {
		line := strings.TrimRight(rows[i], " \t\r")
		if m := re.FindStringSubmatch(line); m != nil {
			return strings.TrimSpace(m[1]), true
		}
	}
	return "", false
}

func TestFooterInputLineReadsBackAsTyped(t *testing.T) {
	re := ompInput(t)
	for _, typed := range []string{"", "hello", "hello world with  spaces", "/model", "é ü 日本語", "100%! <div> a_b-c"} {
		for _, cols := range []int{120, 80, 40} {
			rows := Footer(cols, "stand-in", "/tmp/x/work", typed, false)
			if len(rows) != 2 {
				t.Fatalf("footer has %d rows", len(rows))
			}
			got, found := readInput(re, append([]string{"╰─ an older line of history"}, rows...))
			if !found || got != typed {
				t.Errorf("cols %d: typed %q, the engine reads %q (found %v) from %q", cols, typed, got, found, rows)
			}
			for _, r := range rows {
				if n := len([]rune(r)); n > cols {
					t.Errorf("cols %d: a footer row is %d runes wide", cols, n)
				}
			}
		}
	}
}

func TestFooterClipsLongTextToItsTail(t *testing.T) {
	re := ompInput(t)
	long := strings.Repeat("abcdefghij", 20) + "END"
	rows := Footer(50, "m", "/w", long, false)
	got, found := readInput(re, rows)
	if !found || !strings.HasSuffix(got, "END") || len([]rune(rows[1])) > 50 {
		t.Errorf("long input shows %q in %q", got, rows[1])
	}
}

func TestFooterShowsWorking(t *testing.T) {
	idle := strings.Join(Footer(100, "m", "/w", "", false), "\n")
	busy := strings.Join(Footer(100, "m", "/w", "", true), "\n")
	if detect.Busy("omp", idle) || !detect.Busy("omp", busy) {
		t.Errorf("the helper misreads the fixture's busy marker: idle %q busy %q", idle, busy)
	}
}

func compile(t *testing.T, pattern string) *regexp.Regexp {
	t.Helper()
	re, err := regexp.Compile(pattern)
	if err != nil {
		t.Fatal(err)
	}
	return re
}
