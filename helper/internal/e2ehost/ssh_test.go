package e2ehost

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

const waitLimit = 30 * time.Second

// testStage makes a staged sandbox under a short /tmp folder (shell tools and
// tmux sockets both dislike long paths) and returns it with a runner.
func testStage(t *testing.T) (*Stage, *Runner) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "tsh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	st := NewStage(dir, "sshtest1", "")
	for _, d := range []string{st.Home, st.TogoHome, st.TmuxDir, st.BinDir, st.WorkDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return st, NewRunner(st)
}

func startSSH(t *testing.T) (*SSHServer, *Keys, *Stage) {
	t.Helper()
	st, r := testStage(t)
	keys, err := NewKeys()
	if err != nil {
		t.Fatal(err)
	}
	srv, err := ListenSSH(st, r, keys)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return srv, keys, st
}

func dial(t *testing.T, srv *SSHServer, keys *Keys, user string, keyPEM string) (*ssh.Client, error) {
	t.Helper()
	signer, err := ssh.ParsePrivateKey([]byte(keyPEM))
	if err != nil {
		t.Fatal(err)
	}
	hostKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(keys.HostKeyLine()))
	if err != nil {
		t.Fatal(err)
	}
	return ssh.Dial("tcp", srv.Addr(), &ssh.ClientConfig{
		User:            user,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.FixedHostKey(hostKey),
		Timeout:         waitLimit,
	})
}

func connect(t *testing.T) (*ssh.Client, *Stage) {
	t.Helper()
	srv, keys, st := startSSH(t)
	c, err := dial(t, srv, keys, "e2e", keys.UserKeyPEM())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c, st
}

func TestSSHAuthAndHostKey(t *testing.T) {
	srv, keys, _ := startSSH(t)
	if !strings.HasPrefix(keys.HostKeyLine(), "ssh-ed25519 AAAA") || strings.ContainsAny(keys.HostKeyLine(), "\n") {
		t.Fatalf("host key line = %q", keys.HostKeyLine())
	}
	if !strings.Contains(keys.UserKeyPEM(), "BEGIN OPENSSH PRIVATE KEY") {
		t.Fatalf("user key is not an OpenSSH PEM")
	}
	if c, err := dial(t, srv, keys, "e2e", keys.UserKeyPEM()); err != nil {
		t.Fatalf("contract key refused: %v", err)
	} else {
		c.Close()
	}

	other, err := NewKeys()
	if err != nil {
		t.Fatal(err)
	}
	if c, err := dial(t, srv, keys, "e2e", other.UserKeyPEM()); err == nil {
		c.Close()
		t.Error("a key outside the contract was accepted")
	}
	if c, err := dial(t, srv, keys, "root", keys.UserKeyPEM()); err == nil {
		c.Close()
		t.Error("user root was accepted")
	}

	// A client that pins a different host key must fail.
	signer, _ := ssh.ParsePrivateKey([]byte(keys.UserKeyPEM()))
	if c, err := ssh.Dial("tcp", srv.Addr(), &ssh.ClientConfig{
		User: "e2e", Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.FixedHostKey(signer.PublicKey()), Timeout: waitLimit,
	}); err == nil {
		c.Close()
		t.Error("the host key is the user key")
	}
}

func run(t *testing.T, c *ssh.Client, cmd string, stdin string) (stdout, stderr string, status int) {
	t.Helper()
	s, err := c.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var out, errb bytes.Buffer
	s.Stdout, s.Stderr = &out, &errb
	s.Stdin = strings.NewReader(stdin)
	err = s.Run(cmd)
	switch e := err.(type) {
	case nil:
	case *ssh.ExitError:
		status = e.ExitStatus()
	default:
		t.Fatalf("run %q: %v", cmd, err)
	}
	return out.String(), errb.String(), status
}

func TestSSHExecEnvDirStreamsAndStatus(t *testing.T) {
	c, st := connect(t)
	out, errOut, code := run(t, c, `echo "home=$HOME"; echo "label=$TOGO_TMUX_LABEL"; echo "tmux=${TMUX-unset}"; pwd -P; echo oops 1>&2; exit 3`, "")
	if code != 3 {
		t.Errorf("exit status = %d, want 3", code)
	}
	if strings.TrimSpace(errOut) != "oops" {
		t.Errorf("stderr = %q", errOut)
	}
	workReal, _ := filepath.EvalSymlinks(st.WorkDir)
	for _, want := range []string{"home=" + st.Home, "label=" + st.Label, "tmux=unset", workReal} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	// stdin reaches the command and its end closes it.
	out, _, code = run(t, c, "cat", "framed bytes \x00\xff\n")
	if code != 0 || out != "framed bytes \x00\xff\n" {
		t.Errorf("cat echoed %q status %d", out, code)
	}
	// Exit status 0 is reported, not hidden.
	if _, _, code = run(t, c, "true", ""); code != 0 {
		t.Errorf("true exited %d", code)
	}
}

func TestSSHEnvAllowList(t *testing.T) {
	c, _ := connect(t)
	s, err := c.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Setenv("LC_ALL", "C"); err != nil {
		t.Errorf("LC_ALL refused: %v", err)
	}
	if err := s.Setenv("TERM", "vt100"); err != nil {
		t.Errorf("TERM refused: %v", err)
	}
	if err := s.Setenv("HOME", "/etc"); err == nil {
		t.Error("HOME was accepted")
	}
	if err := s.Setenv("TOGO_HOME", "/etc"); err == nil {
		t.Error("TOGO_HOME was accepted")
	}
	out, err := s.Output(`echo "$LC_ALL $TERM $HOME"`)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(out)); len(got) != 3 || got[0] != "C" || got[1] != "vt100" || got[2] == "/etc" {
		t.Errorf("env = %q", out)
	}
}

func TestSSHUnsupportedChannelsAndRequests(t *testing.T) {
	c, _ := connect(t)
	if ch, _, err := c.OpenChannel("direct-tcpip", ssh.Marshal(struct {
		Host string
		Port uint32
		OH   string
		OP   uint32
	}{"127.0.0.1", 22, "127.0.0.1", 1})); err == nil {
		ch.Close()
		t.Error("direct-tcpip was opened")
	}
	s, err := c.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.RequestSubsystem("sftp"); err == nil {
		t.Error("a subsystem request was accepted")
	}
}

func TestSSHKeepaliveRequest(t *testing.T) {
	c, _ := connect(t)
	ok, _, err := c.SendRequest("keepalive@openssh.com", true, nil)
	if err != nil || !ok {
		t.Errorf("keepalive = %v, %v", ok, err)
	}
}

func TestSSHPtyShellEchoAndResize(t *testing.T) {
	c, _ := connect(t)
	s, err := c.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.RequestPty("xterm-256color", 24, 80, ssh.TerminalModes{}); err != nil {
		t.Fatal(err)
	}
	in, _ := s.StdinPipe()
	outR, outW := io.Pipe()
	s.Stdout = outW
	buf := newSink(outR)

	if err := s.Start(`stty size; echo "term=$TERM"; read l; echo "got:$l"; stty size; read l`); err != nil {
		t.Fatal(err)
	}
	buf.waitFor(t, "24 80")
	buf.waitFor(t, "term=xterm-256color")

	// wantReply true makes the server answer after the resize is applied.
	payload := ssh.Marshal(struct{ Cols, Rows, W, H uint32 }{100, 40, 0, 0})
	if ok, err := s.SendRequest("window-change", true, payload); err != nil || !ok {
		t.Fatalf("window-change = %v, %v", ok, err)
	}
	io.WriteString(in, "hello from the phone\r")
	buf.waitFor(t, "got:hello from the phone")
	buf.waitFor(t, "40 100")
	io.WriteString(in, "\r")
	if err := s.Wait(); err != nil {
		t.Errorf("wait: %v", err)
	}
}

func TestSSHClientLeavingKillsTheChild(t *testing.T) {
	for _, pty := range []bool{false, true} {
		name := map[bool]string{false: "exec", true: "pty"}[pty]
		t.Run(name, func(t *testing.T) {
			c, st := connect(t)
			s, err := c.NewSession()
			if err != nil {
				t.Fatal(err)
			}
			if pty {
				if err := s.RequestPty("xterm", 24, 80, ssh.TerminalModes{}); err != nil {
					t.Fatal(err)
				}
			}
			pidFile := filepath.Join(st.WorkDir, "pid-"+name)
			if err := s.Start(`echo $$ > ` + pidFile + `; exec sleep 300`); err != nil {
				t.Fatal(err)
			}
			var pid int
			waitUntil(t, "the child wrote its pid", func() bool {
				b, err := os.ReadFile(pidFile)
				if err != nil {
					return false
				}
				pid, err = strconv.Atoi(strings.TrimSpace(string(b)))
				return err == nil && pid > 1
			})
			s.Close()
			c.Close()
			waitUntil(t, "the child is gone", func() bool {
				return syscall.Kill(pid, 0) != nil
			})
		})
	}
}

// sink collects a reader's bytes and lets a test wait for text in them.
type sink struct {
	ch   chan []byte
	data []byte
}

func newSink(r io.Reader) *sink {
	s := &sink{ch: make(chan []byte, 64)}
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := r.Read(b)
			if n > 0 {
				s.ch <- append([]byte(nil), b[:n]...)
			}
			if err != nil {
				close(s.ch)
				return
			}
		}
	}()
	return s
}

func (s *sink) waitFor(t *testing.T, want string) {
	t.Helper()
	timeout := time.After(waitLimit)
	for !bytes.Contains(s.data, []byte(want)) {
		select {
		case b, ok := <-s.ch:
			if !ok {
				t.Fatalf("output ended before %q:\n%q", want, s.data)
			}
			s.data = append(s.data, b...)
		case <-timeout:
			t.Fatalf("no %q in output after %s:\n%q", want, waitLimit, s.data)
		}
	}
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
