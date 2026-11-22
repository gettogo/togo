package standin

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/gettogo/togo/helper/internal/harness/fakeapi"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

// runOpenCodeServe is `opencode serve --hostname 127.0.0.1 --port N`, which
// the helper starts for each session (opencode2.yaml endpoint): the v2 API
// of the fake server (fakeapi), with Basic auth (user opencode, the password
// from OPENCODE_PASSWORD), answered from the journal under HOME that the
// terminal stand-in writes. It runs until it is told to stop.
func runOpenCodeServe(ctx context.Context, args []string, stderr io.Writer) int {
	port, password, home := 0, os.Getenv("OPENCODE_PASSWORD"), os.Getenv("HOME")
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--port" {
			port, _ = strconv.Atoi(args[i+1])
		}
	}
	if port <= 0 || password == "" || home == "" {
		fmt.Fprintln(stderr, "togo-standin: opencode serve needs --port, OPENCODE_PASSWORD and HOME")
		return 2
	}
	s := fakeapi.New("opencode", home)
	s.UseV2()
	// The helper is connected from the launch, so a stream opened first starts
	// at the journal's start; a journal that holds a past (an earlier server
	// of this HOME) is not played again, as the real stream has no history.
	fresh := fakeapi.FileSize(sessiongen.OpenCodeJournal(home)) == 0
	if err := s.Start(port, password, fresh); err != nil {
		fmt.Fprintln(stderr, "togo-standin: opencode serve:", err)
		return 3
	}
	<-ctx.Done()
	s.Stop()
	return 0
}
