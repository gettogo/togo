package preview

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// freshName reserves a sandbox name under the real /tmp that no one else
// has: MkdirTemp makes it, the test frees it again for Up to make.
// Cleanup removes it only if it is still a folder - the name came from
// this test.
func freshName(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp(tmpRoot(), "tgp-t")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(d); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if info, err := os.Lstat(d); err == nil && info.IsDir() {
			_ = os.RemoveAll(d)
		}
	})
	return d
}

// notABinary is a file Up can stage but no one can run.
func notABinary(t *testing.T) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "togo")
	if err := os.WriteFile(f, []byte("not a program\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

func onePi() []Job { return []Job{{Agent: "pi", Project: "harbor", Special: "question"}} }

func TestUpRefusesAFolderThatExists(t *testing.T) {
	bin := notABinary(t)
	dir, err := os.MkdirTemp(tmpRoot(), "tgp-t")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	keep := filepath.Join(dir, "keep")
	if err := os.WriteFile(keep, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{dir, t.TempDir(), filepath.Join(t.TempDir(), "tgp-x")} {
		if _, err := Up(context.Background(), Options{TogoBin: bin, PiBin: bin, Root: root, Jobs: onePi(), NoSweep: true}); err == nil {
			t.Errorf("Up accepted %s", root)
		}
	}
	if b, err := os.ReadFile(keep); err != nil || string(b) != "mine" {
		t.Errorf("Up touched the folder it refused: %v", err)
	}
}

// A failed bring-up removes the folder this run made, and only that.
func TestFailedUpRemovesOnlyItsOwnFolder(t *testing.T) {
	bin := notABinary(t)
	for name, opt := range map[string]Options{
		"daemon will not start": {TogoBin: bin, PiBin: bin},
		"stand-in missing":      {TogoBin: bin, PiBin: filepath.Join(t.TempDir(), "absent")},
	} {
		root := freshName(t)
		sib, err := os.MkdirTemp(tmpRoot(), filepath.Base(root)+"-")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(sib)
		opt.Root, opt.Jobs, opt.NoSweep = root, onePi(), true
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		_, err = Up(ctx, opt)
		cancel()
		if err == nil {
			t.Fatalf("%s: Up succeeded", name)
		}
		if _, err := os.Lstat(root); !os.IsNotExist(err) {
			t.Errorf("%s: the folder Up made is still there", name)
		}
		if _, err := os.Lstat(sib); err != nil {
			t.Errorf("%s: a folder with the same prefix went too: %v", name, err)
		}
	}
}

// makeSandbox lays out a sandbox as Up does, with nothing started.
func makeSandbox(t *testing.T) *Preview {
	t.Helper()
	root := freshName(t)
	r, made, err := makeRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	p := &Preview{made: made}
	if err := p.layout(r); err != nil {
		t.Fatal(err)
	}
	if err := p.mkdir(); err != nil {
		t.Fatal(err)
	}
	p.m.Launcher, p.m.Started = os.Getpid(), time.Now()
	if err := writeMarker(p.m); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLayoutCheckRefusesLinksAndForeignMarkers(t *testing.T) {
	good := makeSandbox(t)
	if _, err := checkLayout(good.root); err != nil {
		t.Fatalf("a fresh layout is refused: %v", err)
	}
	elsewhere := t.TempDir()
	keep := filepath.Join(elsewhere, "keep")
	if err := os.WriteFile(keep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	linked := makeSandbox(t)
	if err := os.RemoveAll(linked.togoHome); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, linked.togoHome); err != nil {
		t.Fatal(err)
	}

	// A marker naming another sandbox - one that may well be running.
	other := makeSandbox(t)
	raw, _ := os.ReadFile(good.m.markerPath())
	if err := os.WriteFile(other.m.markerPath(), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	link := freshName(t)
	if err := os.Symlink(good.root, link); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(link)

	for name, root := range map[string]string{
		"togo is a link":             linked.root,
		"marker names another":       other.root,
		"sandbox folder is a link":   link,
		"not under /tmp":             elsewhere,
		"relative climb out of /tmp": filepath.Join(tmpRoot(), "..", filepath.Base(good.root)),
	} {
		if _, err := checkLayout(root); err == nil {
			t.Errorf("%s: layout accepted", name)
		}
		if err := Down(context.Background(), root, nil); err == nil {
			t.Errorf("%s: Down accepted it", name)
		}
	}
	for _, path := range []string{keep, good.m.markerPath(), linked.root, other.root, link} {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("a refusal removed %s: %v", path, err)
		}
	}
	// The untouched sandbox goes down cleanly: nothing of it runs.
	if err := Down(context.Background(), good.root, nil); err != nil {
		t.Errorf("Down of an idle sandbox: %v", err)
	}
	if _, err := os.Lstat(good.root); !os.IsNotExist(err) {
		t.Error("Down left the idle sandbox")
	}
}

func TestHelperEnvTakesNothingOfTheCallers(t *testing.T) {
	for k, v := range map[string]string{
		"PI_CODING_AGENT_DIR": "/nowhere", "PI_CODING_AGENT_SESSION_DIR": "/nowhere",
		"ANTHROPIC_API_KEY": "sk-not-real", "OPENAI_API_KEY": "sk-not-real",
		"TOGO_HOME": "/nowhere", "TMUX": "/nowhere,1,0", "TMPDIR": "/nowhere",
		"LANG": "en_US.UTF-8", "SHELL": "/bin/zsh",
	} {
		t.Setenv(k, v)
	}
	m := layoutOf(filepath.Join(tmpRoot(), "tgp-envtest"))
	env := helperEnv(&m, "/opt/tools/bin/tmux")
	allowed := map[string]bool{"HOME": true, "TOGO_HOME": true, "TOGO_TMUX_LABEL": true,
		"TOGO_WORKSPACE": true, "TOGO_TEST_AWAKE_OFF": true, "TMUX_TMPDIR": true, "PATH": true,
		"LANG": true, "LC_ALL": true, "TERM": true, "USER": true, "LOGNAME": true,
		"SHELL": true, "TMPDIR": true}
	for k := range env {
		if !allowed[k] {
			t.Errorf("the helper gets the caller's %s", k)
		}
	}
	if env["TOGO_HOME"] != m.TogoHome || env["HOME"] != m.Home || env["TMUX_TMPDIR"] != m.Root ||
		env["SHELL"] != "/bin/sh" || env["LANG"] != "en_US.UTF-8" {
		t.Errorf("env %v", env)
	}
	if !strings.HasPrefix(env["PATH"], m.Bin+":/opt/tools/bin:") || strings.Contains(env["PATH"], "nowhere") {
		t.Errorf("PATH %q: want the staged folder, then tmux's, then the system's", env["PATH"])
	}
	if tmp := env["TMPDIR"]; tmp != "" && !strings.HasPrefix(tmp, m.Root+"/") {
		t.Errorf("TMPDIR %q is outside the sandbox", tmp)
	}
	p := &Preview{env: env}
	if got := p.Contract().Env; len(got) != len(env) || got["PATH"] != env["PATH"] || got["TMUX_TMPDIR"] != m.Root {
		t.Errorf("the contract's env %v is not the helper's", got)
	}
}

func TestReadyNeedsEveryPlannedState(t *testing.T) {
	jobs := []Job{{Agent: "pi", Special: "question"}, {Agent: "omp", Special: "failed"},
		{Agent: "opencode", Special: "stopped"}, {Agent: "pi"}}
	titles := []string{"q", "f", "s", "p"}
	ids := []string{"a", "b", "c", "d"}
	ready := func() map[string]*rowState {
		return map[string]*rowState{
			"a": {msgs: 2, asks: 1, phases: map[string]int{"waiting": 1}},
			"b": {msgs: 2, phases: map[string]int{"failed": 1}},
			"c": {msgs: 2, phases: map[string]int{"stopped": 1}},
			"d": {msgs: 2, phases: map[string]int{"completed": 1}},
		}
	}
	if gaps := readyGaps(jobs, titles, ids, ready()); len(gaps) != 0 {
		t.Fatalf("a ready board has gaps: %v", gaps)
	}
	for name, spoil := range map[string]func(map[string]*rowState){
		"question not open yet":  func(r map[string]*rowState) { r["a"].asks = 0 },
		"failed run missing":     func(r map[string]*rowState) { r["b"].phases = map[string]int{"completed": 1} },
		"stopped run missing":    func(r map[string]*rowState) { r["c"].phases = map[string]int{} },
		"plain row unfinished":   func(r map[string]*rowState) { r["d"].phases = map[string]int{"running": 1} },
		"no messages":            func(r map[string]*rowState) { r["d"].msgs = 0 },
		"a second open question": func(r map[string]*rowState) { r["d"].asks = 1 },
	} {
		rows := ready()
		spoil(rows)
		if gaps := readyGaps(jobs, titles, ids, rows); len(gaps) != 1 {
			t.Errorf("%s: gaps %v, want one", name, gaps)
		}
	}
}

// Every pi story lands inside its own window: from Began minutes back,
// over Ran minutes, never after now.
func TestPiSeedStaysInsideItsWindow(t *testing.T) {
	now := time.Now().UTC()
	for i, st := range Stories {
		if st.Agent != "pi" || len(st.Turns) == 0 {
			continue
		}
		file := filepath.Join(t.TempDir(), "desk.jsonl")
		header := `{"type":"session","version":3,"id":"h","timestamp":"` + now.Format(time.RFC3339Nano) + `","cwd":"/w"}` + "\n"
		if err := os.WriteFile(file, []byte(header), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := seedPi(file, i, now); err != nil {
			t.Fatal(err)
		}
		from := now.Add(-time.Duration(st.Began) * time.Minute)
		to := from.Add(time.Duration(st.Ran) * time.Minute)
		raw, _ := os.ReadFile(file)
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n")[1:] {
			_, rest, _ := strings.Cut(line, `"timestamp":"`)
			stamp, _, _ := strings.Cut(rest, `"`)
			at, err := time.Parse(time.RFC3339Nano, stamp)
			if err != nil {
				t.Fatalf("story %d: stamp %q: %v", i, stamp, err)
			}
			if at.Before(from) || at.After(to) || at.After(now) {
				t.Errorf("story %d: record at %v outside %v..%v", i, at, from, to)
			}
		}
	}
}
