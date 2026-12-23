package detect

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/gettogo/togo/helper/internal/wire"
)

// maxAbove is how far above an unboxed question the subject may be. Inside
// a box the whole dialog is searched; outside one, lines further up are
// agent output rather than part of the prompt.
const maxAbove = 10

// displayANSI matches CSI and OSC sequences, including one cut off before
// its final byte, the same way the app's PromptText does.
var displayANSI = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]?|\x1b\\][^\x07\x1b]*(\x07|\x1b\\\\)?")

// CleanLine keeps what a person would read from text captured off a
// terminal: ANSI sequences, box drawing (U+2500-U+257F), block elements
// (U+2580-U+259F) and invisible characters removed, other control
// characters turned into spaces, a menu cursor (❯ › ▸ >) at the start of a
// line removed, runs of white space collapsed, blank lines dropped and at
// most three lines kept. It is the twin of the app's PromptText.clean;
// protocol/fixtures/render/clean.json is the table both are tested on.
func CleanLine(s string) string {
	return strings.Join(cleanRows(s, 3), "\n")
}

// cleanRows is CleanLine's lines, at most n of them, all for 0.
func cleanRows(s string, n int) []string {
	var lines []string
	s = displayANSI.ReplaceAllString(strings.ToValidUTF8(s, ""), "")
	for line := range strings.SplitSeq(s, "\n") {
		line = strings.Map(func(r rune) rune {
			switch {
			case r >= 0x2500 && r <= 0x259F, wire.IsInvisible(r):
				return -1
			case unicode.IsControl(r):
				return ' '
			}
			return r
		}, line)
		line = strings.TrimSpace(line)
		for _, cursor := range []string{"❯", "›", "▸", ">"} {
			if rest, ok := strings.CutPrefix(line, cursor); ok {
				line = rest
				break
			}
		}
		if line = strings.Join(strings.Fields(line), " "); line == "" {
			continue
		}
		if lines = append(lines, line); len(lines) == n {
			break
		}
	}
	return lines
}

// NewSubject cleans text with CleanLine and caps it to the schema's length,
// so the result always passes wire.Subject.Validate. What the lines and
// the length leave out is counted in Omitted. It returns nil when nothing
// readable is left or kind is unknown.
func NewSubject(kind, text string) *wire.Subject {
	if kind != wire.SubjectCommand {
		// A key-hint footer read off the screen is never what is asked about.
		text = DropKeyHints(text)
	}
	whole := strings.Join(cleanRows(text, 0), "\n")
	s := wire.Subject{Kind: kind, Text: truncate(CleanLine(text), wire.MaxSubjectText)}
	s.Omitted = len(whole) - len(s.Text)
	if s.Text == "" || s.Validate() != nil {
		return nil
	}
	return &s
}

// SubjectKindForTool names what an agent tool call is about: shell tools
// run a command, editing tools touch a file, fetch tools open a URL, and
// anything else is shown as text.
func SubjectKindForTool(tool string) string {
	switch strings.ToLower(tool) {
	case "bash", "shell", "exec", "exec_command", "local_shell", "run", "run_command", "unified_exec",
		"run_shell_command", "shell_command", "execute", "powershell":
		return wire.SubjectCommand
	case "edit", "multiedit", "multi_edit", "write", "notebookedit", "apply_patch", "applypatch", "patch",
		"edit_file", "write_file", "create_file", "delete_file", "create", "replace", "search_replace",
		"str_replace", "str_replace_editor":
		return wire.SubjectFile
	case "webfetch", "web_fetch", "fetch":
		return wire.SubjectURL
	}
	return wire.SubjectText
}

// RunsCommand reports whether tool is a shell tool, whatever server or
// group its name starts with ("file_system.bash", "developer__shell"). A
// tool without a name could be one.
func RunsCommand(tool string) bool {
	name := toolName(tool)
	return name == "" || SubjectKindForTool(name) == wire.SubjectCommand
}

// A single underscore belongs to the tool itself, as in run_command.
func toolName(tool string) string {
	if i := strings.LastIndex(tool, "__"); i >= 0 {
		tool = tool[i+2:]
	}
	return tool[strings.LastIndexByte(tool, '.')+1:]
}

// labelKinds are dialog headings whose next line is the subject.
var labelKinds = map[string]string{
	"bash command":  wire.SubjectCommand,
	"shell command": wire.SubjectCommand,
	"command":       wire.SubjectCommand,
	"edit file":     wire.SubjectFile,
	"write file":    wire.SubjectFile,
	"create file":   wire.SubjectFile,
	"update file":   wire.SubjectFile,
	"delete file":   wire.SubjectFile,
	"fetch":         wire.SubjectURL,
	"web fetch":     wire.SubjectURL,
	"fetch url":     wire.SubjectURL,
}

// inline are one-line shapes that carry the subject themselves.
var inline = []struct {
	re   *regexp.Regexp
	kind string
}{
	{regexp.MustCompile(`^\$ (\S.*)$`), wire.SubjectCommand},
	{regexp.MustCompile(`(?i)^(?:bash|shell|exec|command|run): (\S.*)$`), wire.SubjectCommand},
	{regexp.MustCompile(`(?i)^(?:edit|write|create|patch|delete): (\S.*)$`), wire.SubjectFile},
	{regexp.MustCompile(`(?i)^(?:fetch|webfetch|url): (\S.*)$`), wire.SubjectURL},
	{regexp.MustCompile(`^(?:write|edit|create|delete)_file (\S+)`), wire.SubjectFile},
	{regexp.MustCompile(`^• (?:Proposed change to|Edit|Edited|Add|Added|Delete|Deleted|Update|Updated) (.+?)(?: \(\+\d+ -\d+\))?$`), wire.SubjectFile},
	{regexp.MustCompile(`^https?://\S+$`), wire.SubjectURL},
}

const kimiCommandTitle = "▶ Run this command?"

// Kimi 2.5.3 draws the working directory, then "$ " and its command.
// Keep spaces inside the command exactly as drawn. Only one short row
// is known: another row may be a wrap or a second command.
func kimiCommand(lines []string, header, start int) *wire.Subject {
	rows := lines[header+1 : start]
	if len(rows) < 2 || !strings.HasPrefix(strings.TrimSpace(rows[0]), "cwd: ") {
		return shownSubject(wire.SubjectText, kimiCommandTitle, nil, false)
	}
	command, ok := strings.CutPrefix(strings.TrimLeft(rows[1], " "), "$ ")
	if !ok {
		return shownSubject(wire.SubjectText, kimiCommandTitle, nil, false)
	}
	known := len(rows) == 2 && header > 0 && isBorder(lines[header-1]) &&
		cells(lines[header-1])-cells(rows[1]) > edgeRoom &&
		!strings.Contains(command, "…") && !cutDots.MatchString(command)
	return shownSubject(wire.SubjectCommand, kimiCommandTitle, append([]string{command}, rows[2:]...), known)
}

// subjectOf finds the command, file or URL a menu prompt asks about: first
// in the lines between the question (header) and the options (start), then
// upwards from the question, nearest first. The search above stays inside
// the question's box, or within maxAbove lines when it has none.
func subjectOf(lines []string, boxed []bool, header, start int) *wire.Subject {
	if strings.TrimSpace(lines[header]) == kimiCommandTitle {
		return kimiCommand(lines, header, start)
	}
	below := cleaned(lines[header+1 : start])
	if s := scan(below, false); s != nil {
		return s
	}
	lo := header
	for i := header - 1; i >= 0; i-- {
		if boxed[header] && !boxed[i] || !boxed[header] && header-i > maxAbove {
			break
		}
		lo = i
	}
	if s := fenced(lines[lo:header]); s != nil {
		return s
	}
	return scan(cleaned(lines[lo:header]), true)
}

// fenced reads Claude Code 2.1.3xx's dialog: a heading ("Bash command"),
// a tip and a description, then the command between two dashed rules. The
// line after the heading is not the subject there.
func fenced(lines []string) *wire.Subject {
	kind := ""
	for i, l := range lines {
		if k, ok := labelKinds[strings.ToLower(strings.TrimSuffix(CleanLine(l), ":"))]; ok {
			kind = k
			continue
		}
		if kind == "" || !isDashed(l) {
			continue
		}
		for _, n := range lines[i+1:] {
			if isDashed(n) {
				break
			}
			if c := CleanLine(n); c != "" {
				return NewSubject(kind, c)
			}
		}
		return nil
	}
	return nil
}

// isDashed reports whether l is a dashed rule (╌╌╌), which Claude draws
// around the command in a permission dialog.
func isDashed(l string) bool {
	t := strings.TrimSpace(l)
	if t == "" {
		return false
	}
	for _, r := range t {
		if !strings.ContainsRune("╌╍┄┅┈┉", r) {
			return false
		}
	}
	return true
}

// cleaned runs every line through CleanLine on its own, so nested box
// edges and alignment go away while the line positions stay put.
func cleaned(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = CleanLine(l)
	}
	return out
}

// scan looks for a subject in lines, top down or bottom up.
func scan(lines []string, bottomUp bool) *wire.Subject {
	for k := range lines {
		i := k
		if bottomUp {
			i = len(lines) - 1 - k
		}
		l := lines[i]
		if kind, ok := labelKinds[strings.ToLower(strings.TrimSuffix(l, ":"))]; ok {
			for _, next := range lines[i+1:] {
				if next != "" {
					return NewSubject(kind, next)
				}
			}
			continue
		}
		for _, p := range inline {
			if g := p.re.FindStringSubmatch(l); g != nil {
				text := g[0]
				if len(g) > 1 {
					text = g[1]
				}
				return NewSubject(p.kind, text)
			}
		}
	}
	return nil
}

// SameSubject reports whether a prompt read off the screen asks about what
// a permission hook asked about, comparing the words of each (a redraw at
// another width moves the line breaks, never the words). The screen may
// add the folder a command runs in ("<command> in <folder>", Cursor) and
// may show a file relative to the session's folder. Anything cut short on
// screen ("…", "...", or more rows than were read) is not taken as the
// same: when unsure, it is not.
func SameSubject(hook, screen *wire.Subject) bool {
	if hook == nil || screen == nil || screen.Omitted != 0 {
		return false
	}
	h, s := strings.Fields(hook.Text), strings.Fields(cmp.Or(screen.Whole, screen.Text))
	if len(h) == 0 || len(s) == 0 {
		return false
	}
	for _, w := range s {
		if strings.HasSuffix(w, "…") || strings.HasSuffix(w, "...") {
			return false
		}
	}
	switch {
	case slices.Equal(h, s):
		return true
	case len(s) == len(h)+2 && s[len(h)] == "in" && slices.Equal(h, s[:len(h)]):
		return true
	case hook.Kind == wire.SubjectFile && screen.Kind == wire.SubjectFile && len(h) == 1 && len(s) == 1:
		return strings.HasSuffix(h[0], "/"+strings.TrimPrefix(s[0], "./"))
	}
	return false
}
