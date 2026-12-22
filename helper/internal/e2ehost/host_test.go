package e2ehost

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/gettogo/togo/helper/internal/daemon"
)

func TestAppServeCommandAnswersHello(t *testing.T) {
	h, _ := startHost(t)
	c := openServe(t, h.sshDial(t))
	c.hello()
	var listed struct {
		Sessions []json.RawMessage `json:"sessions"`
	}
	c.call("session.list", map[string]any{}, &listed)
	if len(listed.Sessions) != 0 {
		t.Errorf("a fresh helper lists %d sessions", len(listed.Sessions))
	}
	// The serve command used the staged home: its daemon holds the lock there.
	if !daemonRunning(h.stage.TogoHome) {
		t.Error("no daemon runs under the staged TOGO_HOME")
	}
}

func TestControlAuthAndInput(t *testing.T) {
	h, _ := startHost(t)
	if status, _ := h.ctlDo(t, "GET", "/health", "", "wrong"); status != http.StatusUnauthorized {
		t.Errorf("wrong token = %d", status)
	}
	if status, _ := h.ctlDo(t, "GET", "/health", "", ""); status != http.StatusUnauthorized {
		t.Errorf("no token = %d", status)
	}
	if out := h.api(t, "GET", "/health", ""); string(out["ok"]) != "true" {
		t.Errorf("health = %v", out)
	}
	if status, _ := h.ctlDo(t, "GET", "/pane?session=-bad", "", h.contract.Control.Token); status != http.StatusBadRequest {
		t.Errorf("bad session id = %d", status)
	}
	if status, _ := h.ctlDo(t, "GET", "/pane?session=s_aaaaaaaaaa", "", h.contract.Control.Token); status != http.StatusNotFound {
		t.Errorf("unknown session = %d", status)
	}
	if status, _ := h.ctlDo(t, "GET", "/session", "", h.contract.Control.Token); status != http.StatusMethodNotAllowed {
		t.Errorf("GET /session = %d", status)
	}
}

func shellQuoteArgs(argv []string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(q, " ")
}

func TestPtyAttachTypesAndResizes(t *testing.T) {
	h, _ := startHost(t)
	id := h.newSession(t)
	cl := h.sshDial(t)

	srv := openServe(t, cl)
	srv.hello()
	var attach struct {
		Argv []string `json:"argv"`
	}
	srv.call("session.attachCommand", map[string]any{"id": id}, &attach)
	if len(attach.Argv) == 0 {
		t.Fatal("no attach argv")
	}

	s, err := cl.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.RequestPty("xterm-256color", 30, 90, ssh.TerminalModes{}); err != nil {
		t.Fatal(err)
	}
	in, _ := s.StdinPipe()
	outR, outW := io.Pipe()
	s.Stdout = outW
	screen := newSink(outR)
	if err := s.Start(shellQuoteArgs(attach.Argv)); err != nil {
		t.Fatal(err)
	}

	// Typed text is echoed, then the shell runs it; 42 only appears if it ran.
	io.WriteString(in, "echo e2e-$((20+22))\r")
	screen.waitFor(t, "e2e-42")

	// The tmux window follows the SSH window-change.
	wantWidth := func(w int) {
		t.Helper()
		waitUntil(t, "tmux window width "+strconv.Itoa(w), func() bool {
			cmd, err := h.run.Tmux(t.Context(), "display-message", "-p", "-t", "="+id+":", "#{window_width}x#{window_height}")
			if err != nil {
				t.Fatal(err)
			}
			out, _ := cmd.Output()
			return strings.TrimSpace(string(out)) == strconv.Itoa(w)+"x"+strconv.Itoa(map[int]int{90: 30, 100: 40}[w])
		})
	}
	wantWidth(90)
	payload := ssh.Marshal(struct{ Cols, Rows, W, H uint32 }{100, 40, 0, 0})
	if ok, err := s.SendRequest("window-change", true, payload); err != nil || !ok {
		t.Fatalf("window-change = %v, %v", ok, err)
	}
	wantWidth(100)

	// /pane returns what the pane shows.
	waitUntil(t, "pane text holds the output", func() bool {
		var text string
		out := h.api(t, "GET", "/pane?session="+id, "")
		json.Unmarshal(out["text"], &text)
		return strings.Contains(text, "e2e-42")
	})
	out := h.api(t, "GET", "/pane?session="+id, "")
	if string(out["inMode"]) != "0" {
		t.Errorf("inMode = %s", out["inMode"])
	}

	// Leaving the SSH client detaches; the session stays.
	s.Close()
	cl.Close()
	var listed struct {
		Sessions []struct{ ID string } `json:"sessions"`
	}
	if err := h.run.Call(t.Context(), "session.list", map[string]any{}, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Sessions) != 1 || listed.Sessions[0].ID != id {
		t.Errorf("sessions after detach = %+v", listed.Sessions)
	}
}

func daemonPID(t *testing.T, home string) int {
	t.Helper()
	raw, err := os.ReadFile(daemon.PIDPath(home))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func TestHelperRestartKeepsSessions(t *testing.T) {
	h, _ := startHost(t)
	id := h.newSession(t)
	before := daemonPID(t, h.stage.TogoHome)

	h.api(t, "POST", "/helper/restart", "")

	if after := daemonPID(t, h.stage.TogoHome); after == before {
		t.Errorf("daemon pid is still %d after a restart", before)
	}
	// The app's own path reaches the new daemon, and the session is there.
	c := openServe(t, h.sshDial(t))
	c.hello()
	var listed struct {
		Sessions []struct{ ID string } `json:"sessions"`
	}
	c.call("session.list", map[string]any{}, &listed)
	if len(listed.Sessions) != 1 || listed.Sessions[0].ID != id {
		t.Errorf("sessions after restart = %+v, want %s", listed.Sessions, id)
	}
	h.api(t, "GET", "/pane?session="+id, "")
}

func tmuxServerPID(t *testing.T, h *Host) int {
	t.Helper()
	cmd, err := h.run.Tmux(t.Context(), "display-message", "-p", "#{pid}")
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("no staged tmux server: %v", err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	if pid <= 1 {
		t.Fatalf("tmux pid = %q", out)
	}
	return pid
}

func gone(pid int) bool { return syscall.Kill(pid, 0) != nil }

func TestStopRemovesEverythingAndTouchesNothingElse(t *testing.T) {
	h, base := startHost(t)
	h.newSession(t)
	tmuxPID := tmuxServerPID(t, h)
	daemonPid := daemonPID(t, h.stage.TogoHome)
	ctlURL := h.contract.Control.URL

	h.api(t, "POST", "/stop", "")
	select {
	case <-h.StopRequested():
	case <-time.After(waitLimit):
		t.Fatal("/stop did not request a stop")
	}
	h.Stop()

	if _, err := os.Stat(h.stage.Root); !os.IsNotExist(err) {
		t.Errorf("sandbox still exists: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(base, "*")); len(left) != 0 {
		t.Errorf("base holds %v", left)
	}
	waitUntil(t, "the staged tmux server exits", func() bool { return gone(tmuxPID) })
	waitUntil(t, "the staged daemon exits", func() bool { return gone(daemonPid) })
	if _, err := http.Get(ctlURL + "/health"); err == nil {
		t.Error("the control endpoint still answers")
	}
	if c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(h.contract.SSH.Port), time.Second); err == nil {
		c.Close()
		t.Error("the SSH port still accepts connections")
	}

	// Every process the host started ran with the staged environment, and
	// no tmux ran without the staged label. The real ~/.togo never appears.
	realHome, _ := os.UserHomeDir()
	hist := h.run.History()
	var sawTmux, sawTogo bool
	for _, e := range hist {
		if err := Audit(h.stage, e); err != nil {
			t.Errorf("audit: %v", err)
		}
		switch filepath.Base(e.Name) {
		case "tmux":
			sawTmux = true
		case "togo":
			sawTogo = true
		}
		for _, s := range append(append([]string{e.Name, e.Dir}, e.Args...), e.Env...) {
			if strings.Contains(s, filepath.Join(realHome, ".togo")) {
				t.Errorf("%s references the real ~/.togo: %q", e.Name, s)
			}
		}
		for i, a := range e.Args {
			if a == "-L" && i+1 < len(e.Args) && e.Args[i+1] == "togo" {
				t.Errorf("%s addressed the -L togo server", e.Name)
			}
		}
	}
	if !sawTmux || !sawTogo {
		t.Errorf("history lacks tmux (%v) or togo (%v) runs, so the audit proves nothing", sawTmux, sawTogo)
	}
}

func TestStartRefusesToStageUnderRealTogoHome(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	bin := togoBinary(t)
	real, err := os.MkdirTemp("/tmp", "treal")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(real)
	realTogo := filepath.Join(real, ".togo")
	if err := os.MkdirAll(realTogo, 0o700); err != nil {
		t.Fatal(err)
	}
	// The sandbox base itself sits inside the "real" ~/.togo.
	h, err := Start(t.Context(), Options{Base: realTogo, TogoBin: bin, RealHome: real, NoSweep: true, Log: io.Discard})
	if err == nil {
		h.Stop()
		t.Fatal("Start staged a sandbox inside the real ~/.togo")
	}
	if left, _ := os.ReadDir(realTogo); len(left) != 0 {
		t.Errorf("the real ~/.togo gained %d entries", len(left))
	}
}

// startSlowTap runs the staged helper's tap on a pipe that carries output
// until half a second after the process server is gone. The returned func
// reports whether the tap has read it to the end.
func startSlowTap(t *testing.T, h *Host, server int) func() bool {
	t.Helper()
	cmd, err := h.run.Togo(t.Context(), "tap", "s_slowtapabc")
	if err != nil {
		t.Fatal(err)
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// It counts from its first moment, so its counter says it runs.
	counter := filepath.Join(h.stage.TogoHome, "run", "tap", "s_slowtapabc.off")
	waitUntil(t, "the slow tap runs", func() bool { _, err := os.Stat(counter); return err == nil })
	var ended atomic.Bool
	go func() {
		var end time.Time
		for ; end.IsZero() || time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			io.WriteString(in, "output")
			if end.IsZero() && gone(server) {
				end = time.Now().Add(500 * time.Millisecond)
			}
		}
		ended.Store(true)
		in.Close()
		cmd.Wait()
	}()
	return ended.Load
}

func TestSweepRemovesOnlyDeadSandboxes(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	bin := togoBinary(t)
	base, err := os.MkdirTemp("/tmp", "tb")
	if err != nil {
		t.Fatal(err)
	}
	// A cleanup, registered before the hosts' own, so it runs after they stop.
	t.Cleanup(func() { os.RemoveAll(base) })
	start := func() *Host {
		h, err := Start(t.Context(), Options{Base: base, TogoBin: bin, NoSweep: true, Log: io.Discard})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(h.Stop)
		return h
	}
	live, dead := start(), start()
	dead.newSession(t)
	deadTmux := tmuxServerPID(t, dead)
	deadDaemon := daemonPID(t, dead.stage.TogoHome)
	// A tap slow to end: it writes under the sandbox until its pane's pipe
	// closes, half a second after the server is gone.
	slow := startSlowTap(t, dead, deadTmux)

	// A crashed host: its lock is gone, nothing else was cleaned up. Another
	// folder with the tool's prefix but no lock file is somebody else's.
	dead.lock.Close()
	foreign := filepath.Join(base, DirPrefix+"12345")
	if err := os.Mkdir(foreign, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	for _, d := range []string{dead.stage.Root, live.stage.Root, foreign} {
		os.Chtimes(d, old, old)
	}
	// Too young to sweep: a run that is still starting.
	if n := Sweep(base, live.stage.TmuxBin, "/nonexistent-home", time.Hour*2, io.Discard); n != 0 {
		t.Errorf("sweep removed %d sandboxes younger than the age limit", n)
	}

	if n := Sweep(base, live.stage.TmuxBin, "/nonexistent-home", time.Minute, io.Discard); n != 1 {
		t.Errorf("sweep removed %d sandboxes, want 1", n)
	}
	if _, err := os.Stat(dead.stage.Root); !os.IsNotExist(err) {
		t.Error("the dead sandbox survived")
	}
	if !slow() {
		t.Error("the sandbox was removed while a tap still wrote in it")
	}
	waitUntil(t, "the dead sandbox's tmux server exits", func() bool { return gone(deadTmux) })
	waitUntil(t, "the dead sandbox's daemon exits", func() bool { return gone(deadDaemon) })
	if _, err := os.Stat(live.stage.Root); err != nil {
		t.Errorf("the live sandbox was removed: %v", err)
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Errorf("a folder without the tool's lock was removed: %v", err)
	}
	live.api(t, "GET", "/health", "")
}

func TestContractEnvMatchesTheServer(t *testing.T) {
	h, _ := startHost(t)
	c := h.Contract()
	want := map[string]string{
		"TOGO_E2E_USER":          c.SSH.User,
		"TOGO_E2E_ADDRESS":       c.SSH.Address,
		"TOGO_E2E_PORT":          strconv.Itoa(c.SSH.Port),
		"TOGO_E2E_CONTROL_URL":   c.Control.URL,
		"TOGO_E2E_CONTROL_TOKEN": c.Control.Token,
	}
	for k, v := range want {
		if c.Env[k] != v {
			t.Errorf("env %s = %q, want %q", k, c.Env[k], v)
		}
	}
	// The key is one line of padded Base64 over the whole PEM file.
	b64 := c.Env["TOGO_E2E_KEY"]
	if strings.ContainsAny(b64, "\r\n ") {
		t.Fatalf("TOGO_E2E_KEY is not one line")
	}
	pemText, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || string(pemText) != c.SSH.UserKey {
		t.Fatalf("TOGO_E2E_KEY does not decode to the contract key (%v)", err)
	}
	if _, err := ssh.ParsePrivateKey(pemText); err != nil {
		t.Fatal(err)
	}
	// The host key list is SHA256 fingerprints of the server's key.
	hostKey, _, _, _, _ := ssh.ParseAuthorizedKey([]byte(c.SSH.HostKeys[0]))
	if got := c.Env["TOGO_E2E_HOSTKEYS"]; got != ssh.FingerprintSHA256(hostKey) || strings.ContainsAny(got, " ,") {
		t.Errorf("TOGO_E2E_HOSTKEYS = %q, want %q", got, ssh.FingerprintSHA256(hostKey))
	}
	// The server really presents that key.
	var seen string
	signer, _ := ssh.ParsePrivateKey(pemText)
	cl, err := ssh.Dial("tcp", c.Env["TOGO_E2E_ADDRESS"]+":"+c.Env["TOGO_E2E_PORT"], &ssh.ClientConfig{
		User: c.Env["TOGO_E2E_USER"], Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error { seen = ssh.FingerprintSHA256(k); return nil },
		Timeout:         waitLimit,
	})
	if err != nil {
		t.Fatal(err)
	}
	cl.Close()
	if seen != c.Env["TOGO_E2E_HOSTKEYS"] {
		t.Errorf("server key %s, env says %s", seen, c.Env["TOGO_E2E_HOSTKEYS"])
	}
}
