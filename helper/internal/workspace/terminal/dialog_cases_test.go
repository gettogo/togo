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

var crushCase = dialogCase{agent: "crush", folder: "/private/tmp/togo-conformance-tcr03f739f5/tcr03f739f5-w-crush",
	shown: []string{"real-permission"},
	changed: map[string]dialogChange{
		"a second row": {"│   touch conformance-approval.txt                         │\n",
			"│   touch conformance-approval.txt                         │\n                    │   rm -rf ~/work                                          │\n", typedLines},
		"a second row after a blank one": {"│   touch conformance-approval.txt                         │\n                    │                                                          │\n",
			"│   touch conformance-approval.txt                         │\n                    │                                                          │\n                    │   rm -rf ~/work                                          │\n", typedLines},
		"at the edge":     {"│   touch conformance-approval.txt                         │", "│   touch conformance-approval.txt" + strings.Repeat("a", 24) + " │", typedCut},
		"cut with a mark": {"│   touch conformance-approval.txt                         │", "│   touch conformance-approval.t…                          │", typedCut},
		"another tool":    {"│ Tool bash                                                │", "│ Tool edit                                                │", typedKind},
	},
	others: []string{"real-init-question", "real-ask-single-80"}}

var gooseCase = dialogCase{agent: "goose", shown: []string{"real-permission", "real-permission-moved"},
	changed: map[string]dialogChange{
		"another argument": {"        \"command\": \"make\"\n", "        \"command\": \"make\",\n        \"cwd\": \"/etc\"\n", typedLayout},
		"more in the call": {"        \"command\": \"make\"\n", "        \"command\": \"make\\nrm -rf ~/work\"\n", typedLayout},
		"cut in the row":   {"    command: make\n", "    command: mak...\n", typedLayout},
	},
	others: []string{"real-elicit-confirm"}}

var vibeCase = dialogCase{agent: "vibe", shown: []string{"real-permission-80", "real-permission-47"},
	changed: map[string]dialogChange{
		"a second row": {"│ touch x.txt                                                                  │\n",
			"│ touch x.txt                                                                  │\n│ rm -rf ~/work                                                                │\n", typedLines},
		"at the edge":     {"│ touch x.txt                                                                  │", "│ touch x.txt" + strings.Repeat("a", 66) + " │", typedCut},
		"cut with a mark": {"│ touch x.txt                                                                  │", "│ touch x.…                                                                    │", typedCut},
		"another tool":    {"file_system.bash", "file_system.edit", typedLines},
	},
	others: []string{"real-ask-single"}}
