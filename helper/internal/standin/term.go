package standin

import (
	"fmt"
	"io"
	"strings"
	"sync"
)

// term draws the stand-in's screen on an ordinary scrolling terminal: lines
// are printed and scroll into the history as they would for omp, and the
// footer rows (status bar, input line) are redrawn under them. The cursor
// rests at the end of the input line between calls.
type term struct {
	mu    sync.Mutex
	out   io.Writer
	size  func() (rows, cols int)
	model string
	cwd   string
	// footer makes the rows under the output; nil is omp's (Footer).
	footer func(cols int, model, cwd, typed string, busy bool) []string
	badge  func(string) string
	typed  string
	busy   bool
	drawn  int // footer height, cursor on its last row
}

func (t *term) eraseFooter() {
	if t.drawn > 0 {
		fmt.Fprintf(t.out, "\r\x1b[%dA\x1b[J", t.drawn-1)
		t.drawn = 0
	}
}

func (t *term) cols() int {
	_, c := t.size()
	if c < 20 {
		return 80
	}
	return c
}

// draw writes the footer; the caller holds mu.
func (t *term) draw() {
	foot := t.footer
	if foot == nil {
		foot = Footer
	}
	rows := foot(t.cols(), t.model, t.cwd, t.typed, t.busy)
	t.eraseFooter()
	fmt.Fprint(t.out, strings.Join(rows, "\r\n"))
	t.drawn = len(rows)
	if t.badge != nil && strings.HasPrefix(t.typed, "[Pasted ~") {
		// The cursor belongs to the input, including its trailing space.
		fmt.Fprintf(t.out, "\r\x1b[%dA\x1b[%dC", len(rows)-2, 3+len([]rune(t.typed)))
		t.drawn = 2
	}
}

// show redraws the footer with the line's text and the working state.
func (t *term) show(typed string, busy bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.typed, t.busy = typed, busy
	t.draw()
}

// print writes lines above the footer and redraws it.
func (t *term) print(lines ...string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.eraseFooter()
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(strings.ReplaceAll(l, "\n", "\r\n"))
		b.WriteString("\r\n")
	}
	fmt.Fprint(t.out, b.String())
	t.draw()
}
