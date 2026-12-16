package standin

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/gettogo/togo/helper/internal/harness/fakeapi"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

// runOpenCodeServe is `opencode serve --hostname 127.0.0.1 --port N`, which
// the helper starts for each session (opencode2.yaml endpoint): the v2 API
// of the fake server (fakeapi), with Basic auth (user opencode, the password
// from OPENCODE_PASSWORD), answered from the endpoint's journal that the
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
	home = openCodeEndpointHome(home, port, password)
	s := fakeapi.New("opencode", home)
	s.UseV2()
	s.SetModels(ModelProvider,
		fakeapi.AvailableModel{ID: ModelID, Name: ModelName},
		fakeapi.AvailableModel{ID: "standin-2", Name: "Stand-in Alternate"},
	)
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

// A staged host can run several OpenCode sessions under one HOME. Match the
// terminal to its private server, including when a later server reuses a port.
func openCodeEndpointHome(home string, port int, password string) string {
	// A daemon test with one agent in a disposable HOME can keep its
	// database across endpoint replacements, as a real resume does.
	if port <= 0 || os.Getenv("TOGO_STANDIN_SINGLE_SESSION") == "1" {
		return home
	}
	identity := sha256.Sum256([]byte(password))
	return filepath.Join(home, ".togo-test", "endpoints", fmt.Sprintf("%d-%x", port, identity))
}

// stopServer ends the `serve` process listening on port, the server a
// terminal of this stand-in was started against (--server URL), once the
// terminal has quit: the real server is a background service of its own, but
// the helper starts one for each session, so a session that ended leaves
// none behind. It does nothing when no such process runs.
func stopServer(port int) {
	if port <= 0 {
		return
	}
	out, err := exec.Command("ps", "-axo", "pid=,command=").Output()
	if err != nil {
		return
	}
	want := "--port " + strconv.Itoa(port)
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || f[2] != "serve" || !strings.HasSuffix(strings.Join(f, " "), want) {
			continue
		}
		if filepath.Base(f[1]) != "opencode" && filepath.Base(f[1]) != "togo-standin" {
			continue
		}
		if pid, err := strconv.Atoi(f[0]); err == nil && pid > 1 {
			_ = syscall.Kill(pid, syscall.SIGTERM)
		}
	}
}
