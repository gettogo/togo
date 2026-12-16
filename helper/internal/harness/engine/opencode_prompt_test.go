package engine

import "testing"

func TestOpenCodeEditor(t *testing.T) {
	const foot = "┃\n┃  Build · Stub Local\n╹▀▀▀▀▀▀▀\n"
	for _, tc := range []struct {
		name, screen    string
		home, empty, ok bool
	}{
		{"new", "┃\n┃  Ask anything… \"Explain this project\"\n" + foot, true, true, true},
		{"chat", "answer\n\n┃\n┃\n" + foot, false, true, true},
		{"draft", "┃\n┃  at the desk\n" + foot, false, false, true},
		{"badge", "┃\n┃  [Pasted ~1 lines]\n" + foot, false, false, true},
		{"multi", "┃\n┃  first\n┃\n┃  second\n" + foot, false, false, true},
		{"trailing blanks", "┃\n┃  still here\n┃\n┃\n" + foot, false, false, true},
		{"no editor", foot, false, false, false},
		{"incomplete", "┃\n┃\n┃\n┃  Build · Stub Local\n", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, empty, ok := openCodeEditor(tc.screen)
			if home != tc.home || empty != tc.empty || ok != tc.ok {
				t.Fatal(home, empty, ok)
			}
		})
	}
}
