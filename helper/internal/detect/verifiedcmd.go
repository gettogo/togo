package detect

import (
	"encoding/json"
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

// GooseAsks reports the title of Goose's question about a tool call. It
// names neither the tool nor what it would run: the rows above it do.
func GooseAsks(title string) bool {
	return title == strings.TrimPrefix(gooseQuestion, "◆  ") || title == "Do you allow this tool call?"
}

// GooseTool is the tool that Goose's dialog in screen asks about, when all
// of the call is there: from its heading to its last brace. A long line of
// it goes on in the next row, which takes nothing from the call but spaces.
func GooseTool(screen string) (string, bool) {
	screen = "\n" + screen
	at := strings.LastIndex(screen, "\n  Tool approval request\n")
	if at < 0 || len(screen) > maxScreenBytes {
		return "", false
	}
	_, call, _ := strings.Cut(screen[at+1:], "\n")
	end := strings.Index(call, "◆  ")
	if end < 0 {
		return "", false
	}
	var asked struct {
		Tool      string          `json:"tool_name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal([]byte(strings.ReplaceAll(call[:end], "\n", "")), &asked) != nil || asked.Tool == "" || asked.Arguments == nil {
		return "", false
	}
	return asked.Tool, true
}

// gooseTop is where the call starts in lines, the rows above Goose's
// question: at its heading, or at the top when that has scrolled away.
func gooseTop(lines []string) int {
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) == "Tool approval request" {
			return i
		}
	}
	return 0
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
