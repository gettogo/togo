package release

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// NoticesName is the archive member carrying the licence texts of the
// modules linked into the release binary.
const NoticesName = "THIRD_PARTY_NOTICES"

// toolchainModule is the Go toolchain itself when it arrives as a module;
// it is not a dependency of the helper.
const toolchainModule = "golang.org/toolchain"

// moduleKey identifies a module by path and version.
type moduleKey struct{ path, version string }

// LinkedModule is one module whose packages are linked into a built binary,
// with the directory its sources live in.
type LinkedModule struct {
	Path    string
	Version string
	Dir     string
}

// LinkedModules returns the modules linked into binPath, sorted by path and
// version, with each one's source directory resolved by a single go list -m
// run under the pipeline's pinned toolchain and fixed build environment.
// The set comes from the binary's embedded build info, so it is the set for
// that binary's target even when the binary was built elsewhere and signed
// afterwards. The main module and the toolchain module are excluded.
func LinkedModules(ctx context.Context, c Config, t Target, binPath string) ([]LinkedModule, error) {
	bi, err := buildinfo.ReadFile(binPath)
	if err != nil {
		return nil, fmt.Errorf("read build info of %s: %w", binPath, err)
	}
	seen := map[moduleKey]bool{}
	var keys []moduleKey
	for _, d := range bi.Deps {
		path, version := d.Path, d.Version
		if d.Replace != nil {
			path, version = d.Replace.Path, d.Replace.Version
		}
		if path == bi.Main.Path || path == toolchainModule {
			continue
		}
		k := moduleKey{path, version}
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].path != keys[j].path {
			return keys[i].path < keys[j].path
		}
		return keys[i].version < keys[j].version
	})
	if len(keys) == 0 {
		return nil, nil
	}
	dirs, err := moduleDirs(ctx, c, t, keys)
	if err != nil {
		return nil, err
	}
	mods := make([]LinkedModule, 0, len(keys))
	for _, k := range keys {
		dir, ok := dirs[k]
		if !ok {
			return nil, fmt.Errorf("go list does not report a directory for module %s %s", k.path, k.version)
		}
		mods = append(mods, LinkedModule{k.path, k.version, dir})
	}
	return mods, nil
}

// Ask only for the linked modules. Listing the entire graph can require
// downloads for other modules' tests, even after the helper was built.
func moduleDirs(ctx context.Context, c Config, t Target, keys []moduleKey) (map[moduleKey]string, error) {
	pin, err := Toolchain(c.ModuleDir)
	if err != nil {
		return nil, err
	}
	args := []string{"list", "-m", "-f", "{{.Path}} {{.Version}} {{.Dir}}", "--"}
	for _, k := range keys {
		args = append(args, k.path)
	}
	cmd := exec.CommandContext(ctx, c.goBin(), args...)
	cmd.Dir = c.ModuleDir
	cmd.Env = buildEnv(os.Environ(), t, c.SourceDateEpoch, pin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("go list -m in %s: %w\n%s", c.ModuleDir, err, out)
	}
	dirs := map[moduleKey]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		path, rest, _ := strings.Cut(line, " ")
		version, dir, _ := strings.Cut(rest, " ")
		dirs[moduleKey{path, version}] = strings.TrimSpace(dir)
	}
	return dirs, nil
}

// Notices returns the pinned Go licence and the modules linked into
// binPath: one block per module, sorted by path and version, holding the
// module's path, version and its root licence files verbatim. It carries no
// host paths, timestamps or build settings, so equal binaries give equal
// text on any machine.
func Notices(ctx context.Context, c Config, t Target, binPath string) ([]byte, error) {
	mods, err := LinkedModules(ctx, c, t, binPath)
	if err != nil {
		return nil, err
	}
	pin, err := Toolchain(c.ModuleDir)
	if err != nil {
		return nil, err
	}
	// The Go running the release tool need not be the pinned compiler.
	cmd := exec.CommandContext(ctx, c.goBin(), "env", "GOROOT")
	cmd.Dir = c.ModuleDir
	cmd.Env = buildEnv(os.Environ(), t, c.SourceDateEpoch, pin)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("find GOROOT for %s: %w", pin, err)
	}
	root := strings.TrimSpace(string(out))
	if !filepath.IsAbs(root) {
		return nil, fmt.Errorf("missing absolute GOROOT for %s", pin)
	}
	first, err := goNotice(root, pin)
	if err != nil {
		return nil, err
	}
	if len(mods) == 0 {
		return first, nil
	}
	rest, err := renderNotices(mods)
	if err != nil {
		return nil, err
	}
	return bytes.Join([][]byte{first, rest}, []byte("---\n")), nil
}

func goNotice(root, pin string) ([]byte, error) {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "Go %s\n", pin)
	if err := writeLicence(&buf, root, "LICENSE"); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeLicence(buf *bytes.Buffer, dir, name string) error {
	path := filepath.Join(dir, name)
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return fmt.Errorf("empty licence file %s", path)
	}
	fmt.Fprintln(buf, name)
	buf.Write(data)
	if !bytes.HasSuffix(data, []byte{'\n'}) {
		buf.WriteByte('\n')
	}
	return nil
}

// renderNotices assembles the notices text from already-resolved modules.
// Every root licence file of a module is kept, so a module shipping several
// licences lists each of them.
func renderNotices(mods []LinkedModule) ([]byte, error) {
	var buf bytes.Buffer
	for i, m := range mods {
		licences, err := licenceFiles(m.Dir)
		if err != nil {
			return nil, err
		}
		if len(licences) == 0 {
			return nil, fmt.Errorf("module %s %s holds no licence file in %s", m.Path, m.Version, m.Dir)
		}
		fmt.Fprintf(&buf, "module %s %s\n", m.Path, m.Version)
		for _, name := range licences {
			if err := writeLicence(&buf, m.Dir, name); err != nil {
				return nil, fmt.Errorf("module %s %s: %w", m.Path, m.Version, err)
			}
		}
		if i < len(mods)-1 {
			buf.WriteString("---\n")
		}
	}
	return buf.Bytes(), nil
}

// licenceFiles returns the module root's licence file names, sorted: files
// named LICENSE, or starting with LICENSE, LICENCE, COPYING or NOTICE,
// case-insensitively. Only the root is searched, so licences under testdata,
// third_party or vendor subtrees never count.
func licenceFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		if licenceName(e.Name()) {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

func licenceName(name string) bool {
	lower := strings.ToLower(name)
	for _, stem := range []string{"license", "licence", "copying", "notice"} {
		if strings.HasPrefix(lower, stem) {
			return true
		}
	}
	return false
}
