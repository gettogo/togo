package e2ehost

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/gettogo/togo/helper/internal/rpc"
)

var (
	builtMu  sync.Mutex
	builtDir string
	builtBin = map[string]string{}
)

func TestMain(m *testing.M) {
	code := m.Run()
	if builtDir != "" {
		os.RemoveAll(builtDir)
	}
	os.Exit(code)
}

// buildCommand builds ../../cmd/<name> once for the package's tests.
func buildCommand(t *testing.T, name string) string {
	t.Helper()
	builtMu.Lock()
	defer builtMu.Unlock()
	if bin, ok := builtBin[name]; ok {
		return bin
	}
	if builtDir == "" {
		dir, err := os.MkdirTemp("", "e2ehost-bin-")
		if err != nil {
			t.Fatal(err)
		}
		builtDir = dir
	}
	bin := filepath.Join(builtDir, name)
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/"+name).CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", name, err, out)
	}
	builtBin[name] = bin
	return bin
}

func togoBinary(t *testing.T) string { return buildCommand(t, "togo") }

// startHost starts a real host in a short /tmp base of its own.
func startHost(t *testing.T) (*Host, string) {
	t.Helper()
	return startHostWith(t, "")
}

// startHostWith is startHost with a stand-in binary (or none when empty).
func startHostWith(t *testing.T, standin string) (*Host, string) {
	t.Helper()
	return startHostOpts(t, Options{StandinBin: standin})
}

// startHostOpts is startHost with options; Base, TogoBin, NoSweep and Log are
// set here.
func startHostOpts(t *testing.T, opt Options) (*Host, string) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	bin := togoBinary(t)
	base, err := os.MkdirTemp("/tmp", "tb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	opt.Base, opt.TogoBin, opt.NoSweep, opt.Log = base, bin, true, io.Discard
	h, err := Start(t.Context(), opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Stop)
	return h, base
}

func (h *Host) sshDial(t *testing.T) *ssh.Client {
	t.Helper()
	c := h.contract
	signer, err := ssh.ParsePrivateKey([]byte(c.SSH.UserKey))
	if err != nil {
		t.Fatal(err)
	}
	hostKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(c.SSH.HostKeys[0]))
	if err != nil {
		t.Fatal(err)
	}
	cl, err := ssh.Dial("tcp", c.SSH.Address+":"+strconv.Itoa(c.SSH.Port), &ssh.ClientConfig{
		User: c.SSH.User, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.FixedHostKey(hostKey), Timeout: waitLimit,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cl.Close() })
	return cl
}

// appServeCommand is HelperCommand.serveStdio from the app: shellCommand of
// a one-line script, whose quoting wraps it in single quotes because it has
// no quote or backslash.
const appServeCommand = `/bin/sh -c 'for t in "$HOME/.togo/bin/togo" /opt/homebrew/bin/togo /usr/local/bin/togo; do ` +
	`if [ -x "$t" ]; then exec "$t" serve --stdio; fi; done; exec togo serve --stdio'`

// rpcOverSSH is a framed JSON-RPC client on an SSH exec channel.
type rpcOverSSH struct {
	t      *testing.T
	in     io.WriteCloser
	out    io.Reader
	sess   *ssh.Session
	nextID int
}

func openServe(t *testing.T, c *ssh.Client) *rpcOverSSH {
	t.Helper()
	s, err := c.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	in, _ := s.StdinPipe()
	out, _ := s.StdoutPipe()
	if err := s.Start(appServeCommand); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); s.Close() })
	return &rpcOverSSH{t: t, in: in, out: out, sess: s}
}

func (c *rpcOverSSH) call(method string, params, result any) {
	c.t.Helper()
	c.nextID++
	req, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.nextID, "method": method, "params": params})
	if err := rpc.WriteFrame(c.in, req); err != nil {
		c.t.Fatalf("%s: write: %v", method, err)
	}
	for {
		payload, err := rpc.ReadFrame(c.out)
		if err != nil {
			c.t.Fatalf("%s: read: %v", method, err)
		}
		var r rpcReply
		if json.Unmarshal(payload, &r) != nil || r.ID != c.nextID {
			continue
		}
		if r.Error != nil {
			c.t.Fatalf("%s: error %d %s", method, r.Error.Code, r.Error.Message)
		}
		if err := json.Unmarshal(r.Result, result); err != nil {
			c.t.Fatalf("%s: %v", method, err)
		}
		return
	}
}

func (c *rpcOverSSH) hello() {
	c.t.Helper()
	var hello struct {
		Protocol int `json:"protocol"`
		Helper   struct {
			Version string `json:"version"`
		} `json:"helper"`
	}
	c.call("hello", map[string]any{"protocol": 1, "client": map[string]string{"name": "test", "version": "0"}, "capabilities": []string{}}, &hello)
	if hello.Protocol != 1 || hello.Helper.Version == "" {
		c.t.Fatalf("hello = %+v", hello)
	}
}

func (h *Host) ctlDo(t *testing.T, method, path, body string, token string) (int, map[string]json.RawMessage) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, h.contract.Control.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := (&http.Client{Timeout: 2 * waitLimit}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]json.RawMessage
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (h *Host) api(t *testing.T, method, path, body string) map[string]json.RawMessage {
	t.Helper()
	status, out := h.ctlDo(t, method, path, body, h.contract.Control.Token)
	if status != http.StatusOK {
		t.Fatalf("%s %s = %d %s", method, path, status, out["error"])
	}
	return out
}

func (h *Host) newSession(t *testing.T) string {
	t.Helper()
	out := h.api(t, "POST", "/session", `{"agent":"shell","name":"e2e shell"}`)
	var id string
	json.Unmarshal(out["id"], &id)
	if !strings.HasPrefix(id, "s_") {
		t.Fatalf("session id = %q", id)
	}
	return id
}

func (h *Host) newAgentSession(t *testing.T, agent string) string {
	t.Helper()
	out := h.api(t, "POST", "/session", `{"agent":"`+agent+`"}`)
	var id string
	json.Unmarshal(out["id"], &id)
	if !strings.HasPrefix(id, "s_") {
		t.Fatalf("session id = %q", id)
	}
	return id
}
