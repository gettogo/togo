package e2ehost

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const fakeKey = "sk-or-fake-0123456789abcdef-not-a-key"

// fakeOpencode writes a shell script that prints version and returns its folder.
func fakeOpencode(t *testing.T, version string) string {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\necho 'opencode v" + version + "'\n"
	if err := os.WriteFile(filepath.Join(dir, "opencode"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// pathWith puts dir first, then a folder holding only links to tmux and go
// (so a host and the test's build still work, and no opencode is found).
func pathWith(t *testing.T, dir string) string {
	t.Helper()
	togoBinary(t) // build before PATH changes
	tools := t.TempDir()
	for _, tool := range []string{"tmux", "go"} {
		if p, err := exec.LookPath(tool); err == nil {
			if err := os.Symlink(p, filepath.Join(tools, tool)); err != nil {
				t.Fatal(err)
			}
		}
	}
	return strings.Join([]string{dir, tools, "/usr/bin", "/bin"}, ":")
}

func TestRealAgentRefusesWithoutKey(t *testing.T) {
	t.Setenv("PATH", pathWith(t, fakeOpencode(t, "2.2.5")))
	t.Setenv(KeyVar, "")
	_, err := startErr(t, Options{RealAgent: "opencode"})
	if err == nil || !strings.Contains(err.Error(), KeyVar) {
		t.Fatalf("err = %v, want a refusal naming %s", err, KeyVar)
	}
}

func TestRealAgentRefusesMissingBinary(t *testing.T) {
	t.Setenv("PATH", pathWith(t, t.TempDir()))
	t.Setenv(KeyVar, fakeKey)
	_, err := startErr(t, Options{RealAgent: "opencode"})
	if err == nil || !strings.Contains(err.Error(), "no opencode on PATH") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), fakeKey) {
		t.Fatal("the error holds the key")
	}
}

func TestRealAgentRefusesOtherMajorVersions(t *testing.T) {
	for _, v := range []string{"1.4.0", "3.0.1"} {
		t.Setenv("PATH", pathWith(t, fakeOpencode(t, v)))
		t.Setenv(KeyVar, fakeKey)
		_, err := startErr(t, Options{RealAgent: "opencode"})
		if err == nil || !strings.Contains(err.Error(), "not a 2.x") {
			t.Errorf("version %s: err = %v", v, err)
		}
	}
}

func TestRealAgentRefusesOtherAgentsAndModels(t *testing.T) {
	t.Setenv("PATH", pathWith(t, fakeOpencode(t, "2.2.5")))
	t.Setenv(KeyVar, fakeKey)
	for _, opt := range []Options{{RealAgent: "omp"}, {RealAgent: "opencode", RealModel: "local/anything"}} {
		if _, err := startErr(t, opt); err == nil {
			t.Errorf("%+v started", opt)
		}
	}
}

func TestParseMajor(t *testing.T) {
	for in, want := range map[string]int{"opencode v2.2.5\n": 2, "2.0.0": 2, "v10.1.2-beta": 10} {
		if got, _, ok := parseMajor(in); !ok || got != want {
			t.Errorf("parseMajor(%q) = %d %v", in, got, ok)
		}
	}
	if _, _, ok := parseMajor("none"); ok {
		t.Error("parsed a version out of nothing")
	}
}

func TestStageEnvForARealAgent(t *testing.T) {
	st := NewStage("/tmp", "abcd1234", "/usr/bin/tmux")
	for _, kv := range st.Env() {
		if strings.HasPrefix(kv, "XDG_") || strings.HasPrefix(kv, KeyVar) {
			t.Errorf("a stand-in run carries %q", kv)
		}
	}
	st.RealAgent, st.AgentEnv = "opencode", []string{KeyVar + "=" + fakeKey}
	got := map[string]string{}
	for _, kv := range st.Env() {
		k, v, _ := strings.Cut(kv, "=")
		got[k] = v
	}
	if got[KeyVar] != fakeKey {
		t.Errorf("the key is not in the environment")
	}
	for k, v := range map[string]string{
		"XDG_CONFIG_HOME": st.Home + "/.config", "XDG_DATA_HOME": st.Home + "/.local/share",
		"XDG_CACHE_HOME": st.Home + "/.cache", "XDG_STATE_HOME": st.Home + "/.local/state",
	} {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func startErr(t *testing.T, opt Options) (*Host, error) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	base, err := os.MkdirTemp("/tmp", "tb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	opt.Base, opt.TogoBin, opt.NoSweep, opt.Log = base, togoBinary(t), true, &bytes.Buffer{}
	h, err := Start(t.Context(), opt)
	if err == nil {
		t.Cleanup(h.Stop)
	}
	return h, err
}

func TestRealAgentStagesConfigAndKeepsTheKeyOut(t *testing.T) {
	t.Setenv("PATH", pathWith(t, fakeOpencode(t, "2.2.5")))
	t.Setenv(KeyVar, fakeKey)
	var log bytes.Buffer
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	base, err := os.MkdirTemp("/tmp", "tb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	h, err := Start(t.Context(), Options{Base: base, TogoBin: togoBinary(t), NoSweep: true, Log: &log,
		RealAgent: "opencode", RealModel: "openrouter/deepseek/deepseek-v4-flash"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Stop)

	line, err := json.Marshal(h.Contract())
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		RealAgent struct{ Name, Version, Model string }
	}
	if err := json.Unmarshal(line, &c); err != nil {
		t.Fatal(err)
	}
	if c.RealAgent.Name != "opencode" || c.RealAgent.Version != "2.2.5" || c.RealAgent.Model != "openrouter/deepseek/deepseek-v4-flash" {
		t.Errorf("realAgent = %+v", c.RealAgent)
	}
	if bytes.Contains(line, []byte(fakeKey)) || strings.Contains(log.String(), fakeKey) {
		t.Error("the ready line or the host log holds the key")
	}

	st := h.Stage()
	cfg, err := os.ReadFile(filepath.Join(st.XDGConfig(), "opencode", "opencode.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"model": "openrouter/deepseek/deepseek-v4-flash"`, `"autoupdate": false`} {
		if !strings.Contains(string(cfg), want) {
			t.Errorf("config lacks %s:\n%s", want, cfg)
		}
	}
	if dest, err := os.Readlink(filepath.Join(st.BinDir, "opencode")); err != nil || filepath.Base(dest) != "opencode" {
		t.Errorf("opencode link: %q %v", dest, err)
	}

	// The key reaches the staged environment.
	cmd, err := h.Runner().CommandWithEnv(t.Context(), nil, "/bin/sh", "-c", `[ "$`+KeyVar+`" = '`+fakeKey+`' ] && [ "$XDG_CONFIG_HOME" = '`+st.XDGConfig()+`' ]`)
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Run(); err != nil {
		t.Errorf("the staged environment lacks the key or the XDG folders: %v", err)
	}

	// No file the host wrote holds the key. The one exception is the
	// helper's own cache of its login shell's environment, which keeps what
	// agents run with: it must be private to its owner, and the sandbox
	// removal at Stop deletes it. The helper writes the cache to a temporary
	// file beside it and renames that, so the walk can meet the temporary
	// file too; it is held to the same rule.
	cache := filepath.Join(st.TogoHome, "login-shell.json")
	cacheTmp := filepath.Join(st.TogoHome, ".login-shell.json.tmp")
	_ = filepath.WalkDir(st.Root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if p == cache || strings.HasPrefix(p, cacheTmp) {
			if fi, err := d.Info(); err == nil && fi.Mode().Perm() != 0o600 {
				t.Errorf("%s is %v, want 0600", p, fi.Mode().Perm())
			}
			return nil
		}
		if data, err := os.ReadFile(p); err == nil && bytes.Contains(data, []byte(fakeKey)) {
			t.Errorf("%s holds the key", p)
		}
		return nil
	})
}
