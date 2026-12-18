package engine

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/termmenu"
)

// The boxes the prompt taker really takes, as OMP draws them: a field
// after a "> " mark with the cursor drawn in it, and a field after a
// "Path: " label with the terminal's own cursor or, as OMP 19.7 draws
// it, a drawn one. Each test draws into the
// recorded box what the agent shows after the entry is pasted, and checks
// that Enter goes exactly when the field holds the entry.

var recordedFields = []struct{ name, file string }{
	{"marked box", "omp-prompt.ansi"},
	{"label box", "omp-move-prompt.ansi"},
	{"label box with a drawn cursor", "omp-move-prompt-cursor.ansi"},
}

const borderColour = "\x1b[38;2;42;48;56m"

var sgrCode = regexp.MustCompile(`\x1b\[[0-9;:]*m`)

func plainOf(s string) string { return sgrCode.ReplaceAllString(s, "") }

// cellsOf counts the terminal cells of a plain text, a wide character as
// two. It is the test's own count, kept apart from the reader's.
func cellsOf(s string) int {
	n := 0
	for _, r := range s {
		n++
		if r >= 0x2e80 && r <= 0xa4cf || r >= 0xac00 && r <= 0xd7a3 || r >= 0xff00 && r <= 0xff60 {
			n++
		}
	}
	return n
}

// unrepeated is an invented entry of n characters in which no stretch
// repeats, so its start and its end never look alike.
func unrepeated(prefix string, n int) string {
	var b strings.Builder
	for i := 0; b.Len() < n; i++ {
		b.WriteString(prefix + strconv.Itoa(i) + "-")
	}
	return b.String()[:n]
}

// fieldBox is a recorded box and where its field is.
type fieldBox struct {
	lines  []string
	row    int // the field's line
	start  int // byte offset in that line where the field's text begins
	cursor bool
	marked bool // the field follows a "> " mark, not a label
	width  int  // cells the field shows, the cursor's cell and the pad left out
}

func loadFieldBox(t *testing.T, file string) fieldBox {
	t.Helper()
	raw, err := os.ReadFile("../termmenu/testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	b := fieldBox{lines: strings.Split(string(raw), "\n"), row: -1}
	for i, l := range b.lines {
		if k := strings.Index(l, "> \x1b[7m"); k >= 0 && strings.HasPrefix(l, "│") {
			b.row, b.start, b.cursor, b.marked = i, k+2, true, true
		} else if k := strings.Index(l, "Path: "); k >= 0 && strings.HasPrefix(l, "│") {
			b.row, b.start, b.cursor = i, k+len("Path: "), strings.Contains(l, "\x1b[7m")
		}
	}
	if b.row < 0 {
		t.Fatalf("%s: no field", file)
	}
	line := b.lines[b.row]
	right := cellsOf(plainOf(line)) - 1
	b.width = right - cellsOf(plainOf(line[:b.start])) - 2
	return b
}

// draw is the box with the field holding text.
func (b fieldBox) draw(text string) string {
	return b.with(b.fieldLine(text))
}

func (b fieldBox) fieldLine(text string) string {
	line := b.lines[b.row]
	used := cellsOf(plainOf(line[:b.start])) + cellsOf(text) + 1
	cur := ""
	if b.cursor {
		cur = "\x1b[7m \x1b[0m"
		used++
	}
	pad := max(cellsOf(plainOf(line))-used, 0)
	return line[:b.start] + "\x1b[39m" + text + cur + strings.Repeat(" ", pad) + borderColour + "│"
}

func (b fieldBox) with(field string, extra ...func([]string) []string) string {
	lines := append([]string(nil), b.lines...)
	lines[b.row] = field
	for _, f := range extra {
		lines = f(lines)
	}
	return strings.Join(lines, "\n")
}

// blankRow is a row of the box with nothing in it.
func (b fieldBox) blankRow() string {
	for _, l := range b.lines {
		if p := plainOf(l); strings.HasPrefix(p, "│") && strings.TrimSpace(strings.Trim(p, "│")) == "" {
			return l
		}
	}
	return "│"
}

// The ways the box can change under the pin.
func (b fieldBox) swapped(text string) string {
	line := b.fieldLine(text)
	if b.marked {
		return b.with(strings.Replace(line, "> ", "Code: ", 1))
	}
	return b.with(strings.Replace(line, "Path: ", "Name: ", 1))
}

func (b fieldBox) moved(text string) string {
	return b.with(b.fieldLine(text), func(l []string) []string {
		return append(l[:b.row], append([]string{b.blankRow()}, l[b.row:]...)...)
	})
}

func (b fieldBox) gone() string { return b.with(b.blankRow()) }

func (b fieldBox) otherMenu(text string) string {
	s := b.draw(text)
	for _, title := range []string{"Neutral entry check", "Move to directory"} {
		s = strings.Replace(s, " "+title+" ", " Rename session"+strings.Repeat("─", len(title)-len("Rename session"))+" ", 1)
	}
	return s
}

// fieldRig is one session whose pane shows, for each state (entries
// typed, Enters pressed), the screens of that state one read after
// another, the last one staying.
type fieldRig struct {
	e    *Engine
	pane *fakePane
	id   string
	mu   sync.Mutex
	view func(typed, enters int) []string
	at   [2]int
	n    int
	last string
}

var ownSessions atomic.Int64

// ownSession is name made a session of its own: what is kept by session
// for the whole process, such as who may type, is then not shared between
// tests that run side by side.
func ownSession(name string) string { return fmt.Sprintf("%s_%d", name, ownSessions.Add(1)) }

func newFieldRig(t *testing.T, view func(typed, enters int) []string, opts ...func(*Config)) *fieldRig {
	id := ownSession("s1")
	e, pane := newFake(t, id, "1.2.3", opts...)
	r := &fieldRig{e: e, pane: pane, id: id, view: view}
	e.cfg.StyledScreen = func(context.Context, string) (string, error) {
		pane.mu.Lock()
		typed, enters := len(pane.typed), 0
		for _, k := range pane.keys {
			if k == "Enter" {
				enters++
			}
		}
		pane.mu.Unlock()
		r.mu.Lock()
		defer r.mu.Unlock()
		if st := [2]int{typed, enters}; st != r.at {
			r.at, r.n = st, 0
		}
		steps := r.view(typed, enters)
		r.last = steps[min(r.n, len(steps)-1)]
		r.n++
		return r.last, nil
	}
	e.cfg.Screen = func(context.Context, string) (string, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		return plainOf(r.last), nil
	}
	// The terminal's cursor stands after the field's text.
	e.cfg.Cursor = func(context.Context, string) (int, int, bool, error) {
		r.mu.Lock()
		screen := r.last
		r.mu.Unlock()
		p, ok := termmenu.ReadPrompt(screen)
		if !ok {
			return 0, 0, false, nil
		}
		line := plainOf(strings.Split(screen, "\n")[p.Row])
		k := strings.Index(line, ": ")
		if k < 0 {
			return 0, p.Row, true, nil
		}
		rest := strings.TrimSuffix(strings.TrimRight(line[k+2:], " │"), " ")
		return cellsOf(line[:k+2]) + cellsOf(rest), p.Row, true, nil
	}
	return r
}

// answer opens the prompt the pane shows and answers it with the entry.
func (r *fieldRig) answer(t *testing.T, entry string) (harness.ActionResult, int, int) {
	t.Helper()
	ctx := context.Background()
	s, err := r.e.served(ctx, r.id)
	if err != nil {
		t.Fatal(err)
	}
	p, is := r.e.readPrompt(ctx, s)
	if !is || !p.Empty {
		t.Fatalf("the box is not an empty prompt field (read %v)", is)
	}
	r.e.openPrompt(withMenuConv(ctx, s), s, p.Title, p, nil)
	res, err := r.e.answerPrompt(ctx, s, r.e.menus[r.id], entry)
	if err != nil {
		t.Fatal(err)
	}
	r.pane.mu.Lock()
	defer r.pane.mu.Unlock()
	enters := 0
	for _, k := range r.pane.keys {
		if k == "Enter" {
			enters++
		}
	}
	return res, len(r.pane.typed), enters
}

const afterList = "╭─ Choose ─────────╮\n│ ❯ one            │\n│   two            │\n│ ⏎ select  ⎋ back │\n╰──────────────────╯"

// What the field shows after the entry is pasted decides whether Enter
// goes: the entry where it fits, its end filling the field where it does
// not, as many marks where the field hides it. Anything shorter, other or
// added to is not submitted. A field that takes the entry in several
// draws is waited for.
func TestTheFieldMustHoldTheEntryBeforeEnter(t *testing.T) {
	t.Parallel()
	for _, box := range recordedFields {
		b := loadFieldBox(t, box.file)
		w := b.width
		short := "neutral-entry 73"
		exact, over, long := unrepeated("e", w), unrepeated("o", w+1), unrepeated("l", 2*w+5)
		wide := strings.Repeat("鍵", w) // twice as wide as the field
		wideEnd := strings.Repeat("鍵", w/2)
		marks := func(n int) string { return strings.Repeat("•", n) }
		for _, c := range []struct {
			name, entry string
			draws       []string
			enter       bool
		}{
			{"short", short, []string{short}, true},
			{"short, a trailing space", short + " ", []string{short + " "}, true},
			{"exactly fitting", exact, []string{exact}, true},
			{"one over", over, []string{over[1:]}, true},
			{"long", long, []string{long[len(long)-w:]}, true},
			{"long, wide characters", wide, []string{wideEnd}, true},
			{"masked short", short, []string{marks(len(short))}, true},
			{"masked long", long, []string{marks(w)}, true},
			{"short, drawn in several steps", short, []string{short[:3], short[:9], short}, true},
			{"long, drawn in several steps", long, []string{long[:20], long[len(long)-w+30:], long[len(long)-w:]}, true},
			{"masked, drawn in several steps", short, []string{marks(4), marks(len(short))}, true},
			{"short, only part shown", short, []string{short[:9]}, false},
			{"short, other text", short, []string{"neutral-entry 74"}, false},
			{"short, text added at the desk", short, []string{short + "x"}, false},
			{"one over, its start shown", over, []string{over[:w]}, false},
			{"long, its start shown", long, []string{long[:w]}, false},
			{"long, an end not filling the field", long, []string{long[len(long)-w+10:]}, false},
			{"long, text added at the desk", long, []string{long[len(long)-w+1:] + "x"}, false},
			{"long, wide characters not filling", wide, []string{wideEnd[3:]}, false},
			{"masked short, a mark missing", short, []string{marks(len(short) - 1)}, false},
			{"masked short, a mark more", short, []string{marks(len(short) + 1)}, false},
			{"masked long, not filling", long, []string{marks(w - 5)}, false},
		} {
			t.Run(box.name+"/"+c.name, func(t *testing.T) {
				t.Parallel()
				r := newFieldRig(t, func(typed, enters int) []string {
					switch {
					case enters > 0:
						return []string{afterList}
					case typed == 0:
						return []string{b.draw("")}
					}
					out := make([]string, len(c.draws))
					for i, d := range c.draws {
						out[i] = b.draw(d)
					}
					return out
				}, func(cfg *Config) {
					// The fake advances one draw per read. Give it the full
					// production deadline to reach the complete entry.
					if c.enter && len(c.draws) > 1 {
						cfg.Scale = 1
					}
				})
				res, typed, enters := r.answer(t, c.entry)
				if typed != 1 {
					t.Errorf("the entry was typed %d times, want once", typed)
				}
				if c.enter && (enters != 1 || res.Result != harness.ResultApplied) {
					t.Errorf("Enter pressed %d times, result %q (%s); want the entry submitted", enters, res.Result, res.Message)
				}
				if !c.enter && (enters != 0 || res.Result == harness.ResultApplied) {
					t.Errorf("Enter pressed %d times, result %q; want no Enter", enters, res.Result)
				}
			})
		}
	}
}

// The field changed under the pin: before the entry is typed nothing is
// typed, and after it is typed no Enter goes.
func TestTheFieldMustStillBeThePinnedOne(t *testing.T) {
	t.Parallel()
	const entry = "neutral-entry 73"
	for _, box := range recordedFields {
		b := loadFieldBox(t, box.file)
		for _, c := range []struct {
			name    string
			changed func(text string) string
		}{
			{"swapped label", b.swapped},
			{"moved field", b.moved},
			{"field gone", func(string) string { return b.gone() }},
			{"other menu", b.otherMenu},
		} {
			t.Run(box.name+"/"+c.name+" before typing", func(t *testing.T) {
				t.Parallel()
				r := newFieldRig(t, func(typed, enters int) []string {
					if typed == 0 {
						return []string{b.draw(""), c.changed("")}
					}
					return []string{c.changed(entry)}
				})
				res, typed, enters := r.answer(t, entry)
				if typed != 0 || enters != 0 || res.Result == harness.ResultApplied {
					t.Errorf("typed %d, Enter %d, result %q; want nothing typed", typed, enters, res.Result)
				}
			})
			t.Run(box.name+"/"+c.name+" after typing", func(t *testing.T) {
				t.Parallel()
				r := newFieldRig(t, func(typed, enters int) []string {
					switch {
					case enters > 0:
						return []string{afterList}
					case typed == 0:
						return []string{b.draw("")}
					}
					return []string{b.draw(entry[:5]), c.changed(entry)}
				})
				res, typed, enters := r.answer(t, entry)
				if typed != 1 || enters != 0 || res.Result == harness.ResultApplied {
					t.Errorf("typed %d, Enter %d, result %q; want the entry typed and no Enter", typed, enters, res.Result)
				}
			})
		}
	}
}

// A refusal never carries the entry, whatever the field showed.
func TestARefusalNeverRepeatsTheEntry(t *testing.T) {
	t.Parallel()
	const entry = "neutral-entry 73"
	for _, box := range recordedFields {
		b := loadFieldBox(t, box.file)
		r := newFieldRig(t, func(typed, enters int) []string {
			if typed == 0 {
				return []string{b.draw("")}
			}
			return []string{b.draw(entry + "x")}
		})
		res, _, _ := r.answer(t, entry)
		if strings.Contains(res.Message, entry) || (res.Screen != nil && strings.Contains(res.Screen.Title, entry)) {
			t.Errorf("%s: the refusal repeats the entry", box.name)
		}
	}
}
