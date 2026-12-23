package detect

import (
	"slices"
	"strings"
	"testing"
)

func TestVerifiedDialogCommandOnGooseRecordings(t *testing.T) {
	for name, want := range map[string]string{
		"goose/real-permission":       "make",
		"goose/real-permission-moved": "make clean",
	} {
		screen := fixture(t, name)
		for _, input := range []string{screen, mustDetect(t, screen).Snippet} {
			if got := VerifiedDialogCommand("goose", input); got != want {
				t.Errorf("%s: read %q, want %q", name, got, want)
			}
		}
	}
}

func TestVerifiedDialogCommandNeedsWholeUniqueRequest(t *testing.T) {
	s := mustDetect(t, fixture(t, "goose/real-permission")).Snippet
	lines := strings.Split(s, "\n")
	first := slices.Index(lines, "  ▸ shell")
	if first < 0 {
		t.Fatal("no shell row in recording")
	}
	for i := first; i < len(lines); i++ {
		for _, replacement := range []string{"", lines[i] + "\n" + lines[i]} {
			rows := slices.Clone(lines)
			rows[i] = replacement
			if got := VerifiedDialogCommand("goose", strings.Join(rows, "\n")); got != "" {
				t.Errorf("read %q with missing or duplicate row %q", got, lines[i])
			}
		}
	}
	change := func(from, to string) string { return strings.Replace(s, from, to, 1) }
	for name, input := range map[string]string{
		"two requests":     s + "\n" + s,
		"newer prompt":     s + "\n  Tool approval request\n    {",
		"close quote":      change(`"make"`, `"make`),
		"extra field":      change(`"make"`, `"make", "cwd": "/tmp"`),
		"preview mismatch": change("command: make", "command: make clean"),
		"wrapped":          change(`"make"`, "\"ma\nke\""),
		"escaped newline":  change(`"make"`, `"make\nnext"`),
		"truncated":        strings.ReplaceAll(s, "make", "make..."),
		"wide ellipsis":    strings.ReplaceAll(s, "make", "make…"),
		"control":          strings.ReplaceAll(s, "make", "ma\tke"),
		"settled":          change("◆", "◇"),
	} {
		if got := VerifiedDialogCommand("goose", input); got != "" {
			t.Errorf("%s: read %q", name, got)
		}
	}
}

func TestVerifiedDialogCommandRejectsOtherPreviews(t *testing.T) {
	for _, name := range []string{
		"cursor/real-run-command", "cursor/real-run-command-47",
		"droid/real-permission-command-80x24", "droid/real-permission-command-47",
		"cline/real-permission-command", "vibe/real-permission-80",
	} {
		agent, _, _ := strings.Cut(name, "/")
		input := mustDetect(t, fixture(t, name)).Snippet
		if got := VerifiedDialogCommand(agent, input); got != "" {
			t.Errorf("%s: read %q", name, got)
		}
	}
	if got := VerifiedDialogCommand("pi", fixture(t, "goose/real-permission")); got != "" {
		t.Errorf("wrong agent: read %q", got)
	}
}

func TestRunsCommandByTheToolsOwnName(t *testing.T) {
	for tool, want := range map[string]bool{"Bash": true, "shell": true, "developer__shell": true, "file_system.bash": true, "run_command": true, "": true,
		"developer__run_command": true, "file_system.exec_command": true, "mcp__tools.run_shell_command": true, "a.b__write_file": false,
		"write": false, "developer__write": false, "file_system.read": false, "exit_plan_mode": false} {
		if RunsCommand(tool) != want {
			t.Errorf("%q: %v", tool, !want)
		}
	}
}
