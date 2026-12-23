package detect

import (
	"cmp"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/wire"
)

// cutCase is a recorded permission dialog whose command can be drawn
// again with other rows: line is the recorded one.
type cutCase struct {
	file, line string
	// row draws one row of a command, as wide as the recorded line.
	row func(string) string
	// width is the most a row of the command holds.
	width int
}

func boxedRow(pre string, width int, post string) func(string) string {
	return func(s string) string { return pre + s + strings.Repeat(" ", max(0, width-cells(s))) + post }
}

func cutCases(t *testing.T) []cutCase {
	t.Helper()
	cases := []cutCase{
		{"cline/real-long-short-80x40", "   $ printf one", func(s string) string { return " " + s }, 78},
		{"cline/real-long-short-47x40", "   $ printf one", func(s string) string { return " " + s }, 45},
		{"cursor/real-run-command", " $  npm test -- test/users.test.ts in .", func(s string) string { return " " + s }, 78},
		{"cursor/real-run-command-47", " $  touch x.txt in .", func(s string) string { return " " + s }, 45},
		{"vibe/real-permission-80", "", boxedRow("│ ", 76, " │"), 76},
		{"vibe/real-permission-47", "", boxedRow("│ ", 43, " │"), 43},
		{"crush/real-permission", "", boxedRow("   Requesting permis│   ", 55, "│"), 53},
	}
	for i, c := range cases {
		if c.line != "" {
			continue
		}
		command := "touch x.txt"
		if strings.HasPrefix(c.file, "crush/") {
			command = "touch conformance-approval.txt"
		}
		cases[i].line = c.row(command)
	}
	for _, c := range cases {
		if n := strings.Count(fixture(t, c.file), c.line+"\n"); n != 1 {
			t.Fatalf("%s holds its command's row %d times", c.file, n)
		}
	}
	return cases
}

// lead is what the agent draws before the command's first word.
func (c cutCase) lead() string {
	switch {
	case strings.HasPrefix(c.file, "cline/"):
		return "  $ "
	case strings.HasPrefix(c.file, "cursor/"):
		return "$  "
	}
	return ""
}

func (c cutCase) draw(t *testing.T, rows ...string) string {
	t.Helper()
	for i := range rows {
		rows[i] = c.row(rows[i])
	}
	return strings.Replace(fixture(t, c.file), c.line+"\n", strings.Join(rows, "\n")+"\n", 1)
}

func wrapAt(s string, width int) []string {
	var rows []string
	for r := []rune(s); len(r) > 0; {
		n := min(width, len(r))
		rows, r = append(rows, string(r[:n])), r[n:]
	}
	return rows
}

// A request is never whole while a drawn row of its command is not read:
// whatever is drawn, the request holds all of it or says it is cut.
func TestACutCommandNeverReadsAsWhole(t *testing.T) {
	long := "make release " + strings.Repeat("TARGET=all ", 14) + "&& rm -rf build"
	for _, c := range cutCases(t) {
		lead := c.lead()
		tall := []string{lead + "cat <<EOF"}
		for range 60 {
			tall = append(tall, "one more line")
		}
		drawings := map[string][]string{
			"wrapped":       wrapAt(lead+long, c.width),
			"second row":    {lead + "touch x.txt", "rm -rf build"},
			"several lines": {lead + "touch x.txt", "", "cd ..", "rm -rf build"},
			"second prompt": {lead + "touch x.txt", "$ rm -rf build"},
			"rule inside":   {lead + "touch x.txt", "---", "$ rm -rf build"},
			"clipped":       {(lead + long)[:c.width]},
			"clipped wide":  {lead + strings.Repeat("界", (c.width-len(lead))/2)},
			"ellipsis":      {lead + "make release TARGET…"},
			"dots":          {lead + "make release TARGET..."},
			"taller":        tall,
		}
		for name, rows := range drawings {
			t.Run(c.file+"/"+name, func(t *testing.T) {
				all := strings.Join(rows, "\n")
				screen := c.draw(t, rows...)
				panes := map[string]string{"all": screen}
				// The top of a tall dialog leaves a pane of 24 rows.
				if l := strings.Split(strings.TrimRight(screen, "\n"), "\n"); len(l) > 24 {
					panes["24 rows"] = strings.Join(l[len(l)-24:], "\n")
				}
				for pane, s := range panes {
					// A dialog read with nothing to choose is the terminal's.
					p, ok := Detect(s)
					if !ok || len(p.Options) == 0 || p.Subject != nil && p.Subject.Omitted != 0 {
						continue
					}
					if p.Subject == nil || squash(shownWhole(p.Subject)) != squash(strings.TrimPrefix(strings.TrimSpace(all), "$")) {
						t.Errorf("%s: read as whole: %q %+v", pane, p.Title, p.Subject)
					}
				}
			})
		}
	}
}

// Two commands that start alike share a first row; what is drawn below it
// still tells their requests apart.
func TestCutCommandsAreToldApartByWhatIsDrawn(t *testing.T) {
	for _, c := range cutCases(t) {
		a := mustDetect(t, c.draw(t, c.lead()+"touch x.txt", "ls"))
		b := mustDetect(t, c.draw(t, c.lead()+"touch x.txt", "rm -rf build"))
		if Drawn(a.Snippet, a) == Drawn(b.Snippet, b) {
			t.Errorf("%s: two commands are drawn the same", c.file)
		}
	}
}

func shownWhole(s *wire.Subject) string { return cmp.Or(s.Whole, s.Text) }

// The first recordings hold commands of one short row: read as before.
func TestRecordedCommandsStayWhole(t *testing.T) {
	for file, want := range map[string]string{
		"cursor/real-run-command":    "npm test -- test/users.test.ts in .",
		"cursor/real-run-command-47": "touch x.txt in .",
		"vibe/real-permission-80":    "touch x.txt",
		"vibe/real-permission-47":    "touch x.txt",
		"crush/real-permission":      "touch conformance-approval.txt",
	} {
		p := mustDetect(t, fixture(t, file))
		if p.Subject == nil || p.Subject.Text != want || p.Subject.Omitted != 0 || p.Subject.Whole != "" {
			t.Errorf("%s: %+v", file, p.Subject)
		}
	}
	for _, c := range cutCases(t) {
		// Three dots that belong to the command are not a cut.
		p := mustDetect(t, c.draw(t, c.lead()+"printf ./..."))
		if p.Subject == nil || p.Subject.Omitted != 0 {
			t.Errorf("%s: a short command reads as cut: %+v", c.file, p.Subject)
		}
	}
}

// Every recorded long command: whole where the dialog shows all of it, cut
// where it leaves rows out, or where it could have without a sign.
func TestRecordedLongCommands(t *testing.T) {
	cut := map[string]string{ // why
		"cline/real-long-short-80x24":     "drawn as the first of two lines is",
		"cline/real-long-lines-2-80x24":   "one line left out",
		"cline/real-long-multiwrap-47x40": "the last line left out",
		"cline/real-long-lines-4-80x40":   "all there, in a dialog that is full",
		"cline/real-long-lines-7-80x40":   "two lines left out",
		"cline/real-long-heredoc-120x40":  "the last line left out",
		"crush/real-long-lines-2-80x24":   "all there, beside a scroll bar",
		"crush/real-long-tall-47x40":      "scrolls",
		"crush/real-long-tall-120x40":     "scrolls",
		"vibe/real-long-lines-6-80x24":    "all there, in a box that is full",
		"vibe/real-long-lines-8-80x24":    "two lines left out",
		"vibe/real-long-tall-80x24":       "54 lines left out",
		"vibe/real-long-tall-47x40":       "43 lines left out",
	}
	files, _ := filepath.Glob("testdata/*/real-long-*.txt")
	if len(files) != 32 {
		t.Fatalf("%d recordings", len(files))
	}
	for _, f := range files {
		name := strings.TrimSuffix(strings.TrimPrefix(f, "testdata/"), ".txt")
		command, err := os.ReadFile(strings.TrimSuffix(f, ".txt") + ".cmd")
		if err != nil {
			t.Fatal(err)
		}
		s := mustDetect(t, fixture(t, name)).Subject
		if s == nil || s.Kind != wire.SubjectCommand {
			t.Errorf("%s: %+v", name, s)
			continue
		}
		why, isCut := cut[name]
		if isCut != (s.Omitted != 0) {
			t.Errorf("%s: %d bytes left out, %s", name, s.Omitted, why)
		}
		if isCut && s.Omitted != -1 {
			t.Errorf("%s: %d bytes left out, and nothing on screen says how many", name, s.Omitted)
		}
		if !isCut && squash(shownWhole(s)) != squash(string(command)) {
			t.Errorf("%s: read as %q", name, shownWhole(s))
		}
		if isCut && !strings.HasPrefix(squash(string(command)), squash(shownWhole(s))) {
			t.Errorf("%s: shows %q", name, shownWhole(s))
		}
	}
	// Spaces and blank lines are the command's own.
	for name, want := range map[string]string{
		"crush/real-long-spaces-80x40":  "printf a    b   'c     d'",
		"crush/real-long-heredoc-47x40": "tee /dev/null <<'EOF'\nfirst line\n\n  indented line\nlast line\nEOF",
		"vibe/real-long-heredoc-47x40":  "tee /dev/null <<'EOF'\nfirst line\n\n  indented line\nlast line\nEOF",
		"cline/real-long-multi-80x40":   "printf one\nprintf two\nprintf three",
	} {
		if got := shownWhole(mustDetect(t, fixture(t, name)).Subject); got != want {
			t.Errorf("%s: %q", name, got)
		}
	}
	// Cline draws a short command in 24 rows as it does the first line of
	// two, so neither is taken for whole.
	dialog := func(name string) string {
		_, d, _ := strings.Cut(fixture(t, name), "Cline needs permission")
		return strings.ReplaceAll(d, "line01", "one")
	}
	if dialog("cline/real-long-short-80x24") != dialog("cline/real-long-lines-2-80x24") {
		t.Error("the two can be told apart: the rule can be looser")
	}
}

// A request read whole and one that is cut are never the same request,
// though the rows on screen are.
func TestAPaneOfAnotherHeightOpensAnotherRequest(t *testing.T) {
	whole := fixture(t, "vibe/real-long-3-rows-47x40")
	short := strings.Join(paneLines(whole)[24:], "\n") + "\n"
	a, b := mustDetect(t, whole), mustDetect(t, short)
	if a.Subject.Omitted != 0 || b.Subject.Omitted == 0 || a.Subject.Text != b.Subject.Text || a.Fingerprint == b.Fingerprint {
		t.Errorf("whole %+v, cut %+v", a.Subject, b.Subject)
	}
}

// Vibe's labels in parentheses are the title's only where the title or the
// command says so: a command can start with one.
func TestVibeCommandInParenthesesIsNotATitle(t *testing.T) {
	const title = "│ Permission for the file_system.bash tool    │\n│ (touch *)                                   │\n"
	row := boxedRow("│ ", 43, " │\n")
	screen := fixture(t, "vibe/real-permission-47")
	for _, first := range []string{"(cd /tmp)", "(touch *", "(* )"} {
		// Read as the title's or the command's: never left out in silence.
		p := mustDetect(t, strings.Replace(screen, title, row("Permission for the file_system.bash tool")+row(first), 1))
		if p.Subject == nil || p.Subject.Omitted == 0 && !strings.HasPrefix(shownWhole(p.Subject), first) {
			t.Errorf("%q: read as whole: %+v", first, p.Subject)
		}
	}
	for _, rows := range []string{row("Permission for the file_system.bash tool"), title} {
		p := mustDetect(t, strings.Replace(screen, title+row("touch x.txt"), rows, 1))
		if p.Subject == nil || p.Subject.Omitted == 0 {
			t.Errorf("no command, read as whole: %+v", p.Subject)
		}
	}
}

// Characters two columns wide beside Crush's box, or its own edge inside
// the command, hide no row.
func TestCrushRowsAreReadByColumn(t *testing.T) {
	screen := fixture(t, "crush/real-permission")
	const blank = "                    │                                                          │\n"
	at := strings.LastIndex(screen[:strings.Index(screen, " Allow for Session")], blank+blank)
	if at < 0 {
		t.Fatal("the recording has no blank rows over its buttons")
	}
	for _, side := range []string{"                    ", "   界界界界界界界   "} {
		row := side + "│   && rm -rf build │ tee log                              │\n"
		p := mustDetect(t, screen[:at]+row+screen[at+len(blank):])
		if p.Subject == nil || !strings.HasSuffix(p.Subject.Whole, "&& rm -rf build │ tee log") {
			t.Errorf("a second row is not counted: %+v", p.Subject)
		}
	}
	p := mustDetect(t, strings.Replace(screen, "  touch conformance-approval.txt         ", "  touch a          │ tee log             ", 1))
	if p.Subject == nil || p.Subject.Whole != "touch a          │ tee log" {
		t.Errorf("a command lost its bar: %+v", p.Subject)
	}
}

func TestSubjectCountsWhatItLeavesOut(t *testing.T) {
	long := strings.Repeat("x", wire.MaxSubjectText+30)
	for text, want := range map[string]int{
		"echo one": 0, "one\ntwo\nthree": 0, "  a   b ": 0,
		long:                       30,
		"one\ntwo\nthree\nfour":    len("\nfour"),
		"one\ntwo\nthree\n" + long: len("\n") + len(long),
		strings.Repeat("界", wire.MaxSubjectText+2): 6,
	} {
		s := NewSubject(wire.SubjectCommand, text)
		if s == nil || s.Omitted != want || s.Validate() != nil {
			t.Errorf("%.20q: %d bytes left out, want %d", text, s.Omitted, want)
		}
	}
	// Amp's request is read as several lines, of any length.
	s := commandSubject("bash", []string{long})
	if s.Omitted != 30 || s.Validate() != nil {
		t.Errorf("a long command of several lines: %d left out", s.Omitted)
	}
	if SameSubject(&wire.Subject{Kind: wire.SubjectCommand, Text: "ls"}, &wire.Subject{Kind: wire.SubjectCommand, Text: "ls", Omitted: 9}) {
		t.Error("a cut dialog is taken for the hook's command")
	}
}

func TestVibePermissionNamesItsKind(t *testing.T) {
	s := fixture(t, "vibe/real-permission-80")
	for tool, want := range map[string]string{
		"file_system.write_file":   wire.SubjectFile,
		"file_system.read":         wire.SubjectText,
		"file_system.exec_command": wire.SubjectCommand,
		"file_system.bash":         wire.SubjectCommand,
	} {
		screen := strings.Replace(s, "file_system.bash", tool, 1)
		if got := mustDetect(t, screen).Subject; got == nil || got.Kind != want || got.Omitted != 0 {
			t.Errorf("%s: %+v, want %q", tool, got, want)
		}
	}
}
