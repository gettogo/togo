package session

import "context"

// Internals the external tests pin.
var LaunchWrapper = launchWrapper

var TmuxConf = tmuxConf

var MouseBindings = func(target string) [][2]string {
	var out [][2]string
	for _, b := range mouseBindings(target) {
		out = append(out, [2]string{b.Key, b.Cmd})
	}
	return out
}

const (
	PosixWrapper = posixWrapper
	FishWrapper  = fishWrapper
	OptionArgv   = optionArgv
)

var ScrollExitTables = scrollExitTables

const ScrollExitKey = "User900"

var TmuxAtLeast = tmuxAtLeast

// OnChecked runs f where an operation has looked at the session it acts
// on and is about to act.
func OnChecked(s *Service, f func(op string)) { s.checked = f }

// SetServerFolder replaces the lookup of the tmux server's own folder and
// returns what puts it back.
func SetServerFolder(f func(context.Context, int) (string, error)) func() {
	was := serverFolder
	serverFolder = f
	return func() { serverFolder = was }
}
