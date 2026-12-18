package detect

import (
	"slices"
	"strings"
)

// VerifiedDialogCommand returns a command only when the permission dialog
// itself shows the entire argument. This is display evidence only.
func VerifiedDialogCommand(agent, screen string) string {
	if agent != "goose" || len(screen) > maxScreenBytes {
		return ""
	}
	// Prompt.Snippet drops empty lines. Accept the recording too, without
	// cleaning or joining any of the command's characters.
	lines := strings.Split(screen, "\n")
	screen = strings.Join(slices.DeleteFunc(lines, func(s string) bool { return s == "" }), "\n")
	if strings.Count(screen, "  ▸ shell\n") != 1 || strings.Count(screen, "    command: ") != 1 ||
		strings.Count(screen, "  Tool approval request\n") != 1 || strings.Count(screen, gooseQuestion) != 1 {
		return ""
	}
	before, rest, ok := strings.Cut(screen, gooseArgument)
	if !ok {
		return ""
	}
	command, choices, ok := strings.Cut(rest, gooseEnd)
	if !ok || !drawable(command) || strings.ContainsAny(command, "\"\\\n") ||
		strings.Contains(command, "...") || strings.TrimSpace(command) == "" {
		return ""
	}
	// An unescaped JSON string has to agree byte for byte with the shell
	// row immediately above it. Even a single lost space fails closed.
	if !strings.HasSuffix("\n"+before, "\n  ▸ shell\n    command: "+command) {
		return ""
	}
	switch choices {
	case gooseAllow, gooseDeny, gooseDeny + "\n^[[B":
		return command
	}
	return ""
}

// Goose 1.57.0, testdata/goose/real-permission{,-moved}.txt. The quoted
// value, both closing braces and the live menu must all be present. A
// completed request has a hollow diamond. Moving the selection to Deny
// left the literal down-arrow key echo below the menu in the recording.
const (
	gooseArgument = `
  Tool approval request
    {
      "tool_name": "shell",
      "arguments": {
        "command": "`
	gooseQuestion = "◆  Goose would like to call the above tool, do you allow?"
	gooseEnd      = `"
      }
    }
` + gooseQuestion + "\n"
	gooseAllow = `│  ● Allow (Allow the tool call once)
│  ○ Always Allow
│  ○ Deny
│  ○ Cancel
└`
	gooseDeny = `│  ○ Allow
│  ○ Always Allow
│  ● Deny (Deny the tool call)
│  ○ Cancel
└`
)
