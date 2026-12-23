package terminal

import (
	"strings"

	"github.com/gettogo/togo/helper/internal/detect"
)

// gooseDialog (1.57.0): the whole call as JSON, which also shows every
// other argument, under a row of its own with the command.
func gooseDialog(rows []string) (drawnCommand, string) {
	command := detect.VerifiedDialogCommand("goose", strings.Join(rows, "\n"))
	if command == "" {
		return drawnCommand{}, typedLayout
	}
	return drawnCommand{command: command}, ""
}
