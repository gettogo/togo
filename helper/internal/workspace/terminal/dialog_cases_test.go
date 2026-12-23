package terminal

import "strings"

// Edits of the recordings that show less, more or something else.

var copilotCase = dialogCase{agent: "copilot",
	shown: []string{"real-run-command-80x24", "real-run-command-47col", "real-run-command-repo-80x24", "real-run-command-repo-47col"},
	changed: map[string]dialogChange{
		"a second row": {"│ │ touch probe.txt                                                          │ │\n",
			"│ │ touch probe.txt                                                          │ │\n│ │ rm -rf ~/work                                                            │ │\n", typedLines},
		"up to the edge":    {"│ │ touch probe.txt                                                          │ │", "│ │ touch probe.txt " + strings.Repeat("a", 56) + "  │ │", ""},
		"at the edge":       {"│ │ touch probe.txt                                                          │ │", "│ │ touch probe.txt " + strings.Repeat("a", 57) + " │ │", typedCut},
		"cut with a mark":   {"│ │ touch probe.txt                                                          │ │", "│ │ touch probe.txt…                                                         │ │", typedCut},
		"another alphabet":  {"│ │ touch probe.txt                                                          │ │", "│ │ touch prоbe.txt                                                          │ │", typedLayout},
		"no box of its own": {"│ ╭──────────────────────────────────────────────────────────────────────────╮ │\n", "", typedLayout},
	},
	others: []string{"real-url-access", "real-path-access-80x40"}}

var cursorCase = dialogCase{agent: "cursor", folder: ".",
	shown: []string{"real-run-command", "real-run-command-47"},
	changed: map[string]dialogChange{
		"a second row":      {" $  npm test -- test/users.test.ts in .\n", " $  npm test -- test/users.test.ts\n    && rm -rf ~/work in .\n", typedLines},
		"the end not drawn": {" $  npm test -- test/users.test.ts in .\n", " $  npm test -- test/users.test.ts\n", typedLayout},
		"cut with a mark":   {" $  npm test -- test/users.test.ts in .\n", " $  npm test -- test/users.t… in .\n", typedCut},
		"over the pane":     {" $  npm test -- test/users.test.ts in .\n", " $  npm test " + strings.Repeat("a", 70) + " in .\n", typedCut},
	},
	others: []string{"real-plan-ready", "real-workspace-trust", "real-ask-single"}}

var kimiCase = dialogCase{agent: "kimi", folder: "/tmp/w/proj", shown: []string{"real-run-command"},
	changed: map[string]dialogChange{
		"a second row":    {"   $ make\n", "   $ make\n     rm -rf ~/work\n", typedLines},
		"no folder":       {"   cwd: /tmp/w/proj\n", "", typedLayout},
		"cut with a mark": {"   $ make\n", "   $ mak…\n", typedCut},
		"over the pane":   {"   $ make\n", "   $ make " + strings.Repeat("a", 115) + "\n", typedCut},
	},
	others: []string{"real-plan-review", "real-ask-single"}}
