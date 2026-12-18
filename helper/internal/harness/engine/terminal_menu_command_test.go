package engine

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/session"
)

// The Enter that runs a command typed for the phone rests on one last
// read of the screen. A read that fails, a dialog that took the screen
// meanwhile (though one of its rows ends with the command) and a line
// changed at the desk each get no Enter; the command as typed gets one.
func TestCommandEnterNeedsTheLastRead(t *testing.T) {
	const id = "s_fakefake21"
	const before = "fake 1.2.3\n\n> \n"
	typed := "fake 1.2.3\n\n> /model\n  /model   Choose the model\n"
	for _, tc := range []struct {
		name   string
		screen string
		err    error
		enter  bool
		why    string
	}{
		{name: "the command as typed", screen: typed, enter: true},
		{name: "a read that fails", err: errors.New("capture failed"), why: "could not be read"},
		{name: "a dialog over the input", screen: "Run which command?\n  1. /help\n❯ 2. /model\n", why: "dialog"},
		{name: "dialog above an unchanged command", screen: "Update available\n[Confirm] [Cancel]\n\n> /model\n", why: "dialog"},
		{name: "a line changed at the desk", screen: "fake 1.2.3\n\n> /model x\n", why: "joined to other text"},
		{name: "a line emptied at the desk", screen: before, why: "does not show"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, pane := newFake(t, id, "1.2.3", func(c *Config) {
				c.Screen = func(context.Context, string) (string, error) { return tc.screen, tc.err }
			})
			s, err := e.served(context.Background(), id)
			if err != nil {
				t.Fatal(err)
			}
			// The fake lists commands as "  /model   Choose the model".
			check := session.NewTypedCheck("fake", before, "/model").ListedBy(regexp.MustCompile(`^  /([a-z0-9-]+) {2,}\S.*$`))
			_, why, err := e.enterOn(context.Background(), s, func(screen string) error {
				return e.verifyWithHint(t.Context(), s, check, screen, "", false)
			})
			if err != nil {
				t.Fatal(err)
			}
			pane.mu.Lock()
			entered := slices.Contains(pane.keys, "Enter")
			pane.mu.Unlock()
			if entered != tc.enter || (why == nil) != tc.enter {
				t.Fatalf("Enter pressed = %v, why = %v; want pressed = %v", entered, why, tc.enter)
			}
			if why != nil && !strings.Contains(why.Error(), tc.why) {
				t.Fatalf("why = %q, want it to say %q", why, tc.why)
			}
		})
	}
}
