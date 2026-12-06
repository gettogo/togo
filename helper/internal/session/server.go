package session

import (
	"context"
	"fmt"
	"strings"

	"github.com/gettogo/togo/helper/internal/tmux"
)

// tmuxConf is the config of the togo tmux server, written by NewService.
//
// Every line must parse on tmux 3.2: a config error makes tmux open the
// first pane in view-mode showing the error, where typing does nothing.
// allow-passthrough came with tmux 3.3, so it is set with -q, which keeps
// an unknown option quiet.
var tmuxConf = baseConf + mouseConf() + scrollExitConf()

const baseConf = `set -g mouse on
set -g set-clipboard on
set -s escape-time 25
set -s exit-empty off
set -g history-limit 50000
set -g default-terminal "tmux-256color"
set -g status off
set-environment -g COLORTERM truecolor
set -as terminal-features 'xterm*:RGB'
set -gq allow-passthrough on
set -s extended-keys on
set -as terminal-features 'xterm*:extkeys'
`

// mouseBinding is one root-table mouse binding. An empty Cmd unbinds Key.
type mouseBinding struct {
	Key string
	Cmd string
}

// mouseBindings returns the root-table mouse bindings with target as the
// pane the event is for.
//
// The app turns a swipe into wheel events or a one-finger left-button drag,
// and a two-finger tap into a right click. tmux's defaults assume a mouse
// and a person who can leave copy-mode: for a full-screen app on the
// alternate screen that did not ask for the mouse they enter copy-mode,
// which has no history there, and the pane freezes on "[n/0]" until Esc.
// A pane already in a mode, or whose program asked for the mouse, gets the
// event as is. On the alternate screen without mouse reporting the wheel
// becomes arrow keys (xterm's alternate scroll) and drags and clicks do
// nothing; the app has its own selection. Elsewhere the defaults stand: the
// wheel up and a drag enter copy-mode.
//
// The wheel bindings are needed on tmux 3.4 and older, whose default wheel
// binding lacks alternate_on (3.6a's has it; the drag and click defaults
// still lack it). The right click menu, whose entries kill and respawn the
// pane, is removed: a stray two-finger tap must not offer it.
//
// Only if-shell -F and plain commands are used, so the text parses on tmux
// 3.2. A binding is one command: a top-level ";" would end the line in
// tmux.conf, so the first click's select-pane (MouseDown1Pane) is not repeated.
func mouseBindings(target string) []mouseBinding {
	const pass = "#{||:#{pane_in_mode},#{mouse_any_flag}}"
	ifs := func(cond, yes, no string) string {
		return fmt.Sprintf(`if -F -t %s "%s" "%s" "%s"`, target, cond, yes, no)
	}
	alt := func(yes, no string) string { return ifs("#{alternate_on}", yes, no) }
	// quoted nests a command inside one level of double quotes.
	quoted := func(cmd string) string { return strings.NewReplacer(`"`, `'`).Replace(cmd) }
	arrow := func(key string) string { return fmt.Sprintf("send-keys -t %s -N 3 %s", target, key) }
	multi := func(word string) string {
		return fmt.Sprintf("copy-mode -H -t %[1]s ; send-keys -t %[1]s -X %s ; run-shell -d 0.3 ; send-keys -t %[1]s -X copy-pipe-and-cancel", target, word)
	}
	return []mouseBinding{
		{"WheelUpPane", ifs(pass, "send -M", quoted(alt(arrow("Up"), "copy-mode -e -t "+target)))},
		{"WheelDownPane", ifs(pass, "send -M", quoted(alt(arrow("Down"), "send -M")))},
		{"MouseDrag1Pane", ifs(pass, "send -M", quoted(alt("", "copy-mode -M -t "+target)))},
		{"DoubleClick1Pane", ifs(pass, "send -M", quoted(alt("", multi("select-word"))))},
		{"TripleClick1Pane", ifs(pass, "send -M", quoted(alt("", multi("select-line"))))},
		{"MouseDown3Pane", fmt.Sprintf(`if -F -t %s "#{mouse_any_flag}" "send -M"`, target)},
		{"M-MouseDown3Pane", ""},
		{"MouseDown3Status", ""},
		{"M-MouseDown3Status", ""},
		{"MouseDown3StatusLeft", ""},
		{"M-MouseDown3StatusLeft", ""},
	}
}

func mouseConf() string {
	var s string
	for _, b := range mouseBindings("=") {
		if b.Cmd == "" {
			s += "unbind -n " + b.Key + "\n"
			continue
		}
		s += "bind -n " + b.Key + " " + b.Cmd + "\n"
	}
	return s
}

// ScrollbackExit is the byte sequence a terminal client writes right before
// the user's input to leave tmux's scroll-back (copy mode) first. tmux's
// copy mode takes typed keys as its own commands, so the first key typed
// after scrolling back would otherwise be lost or, worse, run as a copy-mode
// command. The sequence is a tmux user key: tmux consumes it in every key
// table and never passes it to the pane's program.
const ScrollbackExit = "\x1b[7767~"

const scrollExitUserKey = 900

// How long tmux waits after an Escape for the rest of a key, in
// milliseconds. At zero tmux waits 1 ms, so a key split across terminal
// reads loses its Escape to the program, which interrupts an agent. 25 is
// long enough for the rest of a key sent in one piece to arrive and too
// short to notice on a lone Escape. baseConf carries the same number.
const scrollExitEscapeTime = "25"

var scrollExitTables = []string{"root", "copy-mode", "copy-mode-vi", "prefix"}

// scrollExitBindings returns one binding per key table for the scroll-back
// exit key. Everywhere it runs copy-mode -q, which leaves every mode the
// pane is in: a pane can be several modes deep (copy mode entered over
// view-mode, which shows the output of run-shell), and one cancel would
// leave only the top one. The root table needs it for the modes that use
// that table (the clock), and does nothing for a pane in no mode, so the
// key is harmless when the pane is not scrolled back. The prefix table
// needs it too: with the prefix key pending tmux looks the key up there,
// finds nothing, and would then eat the next byte.
//
// Only if-shell -F and plain commands are used, so the text parses on tmux
// 3.2.
func scrollExitBindings() []tmux.KeyBinding {
	key := fmt.Sprintf("User%d", scrollExitUserKey)
	return []tmux.KeyBinding{
		{Table: "root", Key: key, Cmd: `if-shell -F "#{pane_in_mode}" "copy-mode -q"`},
		{Table: "copy-mode", Key: key, Cmd: "copy-mode -q"},
		{Table: "copy-mode-vi", Key: key, Cmd: "copy-mode -q"},
		{Table: "prefix", Key: key, Cmd: `if-shell -F "#{pane_in_mode}" "copy-mode -q"`},
	}
}

func scrollExitConf() string {
	s := fmt.Sprintf("set -s user-keys[%d] '%s'\n", scrollExitUserKey, ScrollbackExit)
	for _, b := range scrollExitBindings() {
		s += "bind -T " + b.Table + " " + b.Key + " " + b.Cmd + "\n"
	}
	return s
}

// scrollbackExit returns ScrollbackExit when the running togo tmux server
// has the key and all its bindings, and "" otherwise. A client that was
// told the sequence writes it into the terminal, so it must never be told
// while a binding is missing: the bytes would reach the agent as input.
//
// Tmux 3.4 is the oldest version on which the split-key behavior is tested.
func (s *Service) scrollbackExit(ctx context.Context) string {
	version, ok, err := s.Tmux.UserKey(ctx, scrollExitUserKey, ScrollbackExit, scrollExitTables)
	if err != nil {
		s.logf("tmux scroll-back exit key: %v", err)
		return ""
	}
	if !ok || !tmuxAtLeast(version, 3, 4) {
		return ""
	}
	// The daemon can start before the server exists, so its startup
	// KeepServer call may have had nothing to configure.
	if err := s.setScrollExitEscapeTime(ctx); err != nil {
		s.logf("tmux scroll-back exit key: %v", err)
		return ""
	}
	return ScrollbackExit
}

func (s *Service) setScrollExitEscapeTime(ctx context.Context) error {
	if err := s.Tmux.SetServerOption(ctx, "escape-time", scrollExitEscapeTime); err != nil {
		return fmt.Errorf("tmux scroll-back escape time: %w", err)
	}
	return nil
}

// tmuxAtLeast reports whether a tmux version string ("3.4", "3.6a",
// "next-3.7") is major.minor or newer. A string it cannot read is not.
func tmuxAtLeast(version string, major, minor int) bool {
	var a, b int
	if n, _ := fmt.Sscanf(strings.TrimPrefix(version, "next-"), "%d.%d", &a, &b); n != 2 {
		return false
	}
	return a > major || (a == major && b >= minor)
}

// KeepServer applies exit-empty off and the mouse bindings to a togo tmux
// server that is already running. tmux reads tmuxConf only when it starts a
// server, so a server started by an older helper would still exit with its
// last session (the next start would offer that session as lost to a
// restart), would freeze full-screen apps on a swipe or tap, and would lack
// the scroll-back exit key. Rebinding is idempotent.
func (s *Service) KeepServer(ctx context.Context) error {
	version, err := s.Tmux.ServerVersion(ctx)
	if err != nil {
		return fmt.Errorf("tmux server version: %w", err)
	}
	if version == "" {
		return nil
	}
	if err := s.Tmux.SetServerOption(ctx, "exit-empty", "off"); err != nil {
		return fmt.Errorf("tmux exit-empty: %w", err)
	}
	var bind []tmux.RootBinding
	for _, b := range mouseBindings("=") {
		bind = append(bind, tmux.RootBinding{Key: b.Key, Cmd: b.Cmd})
	}
	if err := s.Tmux.BindRoot(ctx, bind); err != nil {
		return fmt.Errorf("tmux mouse bindings: %w", err)
	}
	if err := s.setScrollExitEscapeTime(ctx); err != nil {
		return err
	}
	if err := s.Tmux.SetServerOption(ctx, fmt.Sprintf("user-keys[%d]", scrollExitUserKey), ScrollbackExit); err != nil {
		return fmt.Errorf("tmux scroll-back exit key: %w", err)
	}
	if err := s.Tmux.BindKeys(ctx, scrollExitBindings()); err != nil {
		return fmt.Errorf("tmux scroll-back exit bindings: %w", err)
	}
	return nil
}
