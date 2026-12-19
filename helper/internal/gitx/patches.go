package gitx

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/wire"
)

// Patches captures tracked changes relative to one commit, including
// changes in the index. The keys are the original tool mentions. No
// truncated prefix is ever a patch, even when the transport could fit it.
func (g *Git) Patches(ctx context.Context, dir string, mentions []string, perFile, total int) (string, map[string]string, error) {
	if !filepath.IsAbs(dir) || perFile <= 0 || total <= 0 || len(mentions) == 0 {
		return "", nil, nil
	}
	cwd, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", nil, err
	}
	root, err := g.Toplevel(ctx, cwd)
	if err != nil || root == "" {
		return "", nil, err
	}
	prefix, err := filepath.Rel(root, cwd)
	if err != nil || !filepath.IsLocal(prefix) {
		return "", nil, err
	}
	base, err := g.ResolveCommit(ctx, root, "HEAD")
	if err != nil || !wire.ValidCommitHash(base) {
		return "", nil, err
	}
	args := append([]string{"diff"}, diffFlags()...)
	args = append(args, "--find-renames")
	names, cut, err := g.Run(ctx, root, listLimit, append(args, "--name-status", "-z", base, "--", prefix)...)
	if err != nil || cut {
		return "", nil, err
	}
	files := changedPaths(names)
	patches := make(map[string]string)
	for _, name := range mentions {
		if total == 0 {
			break
		}
		path, ok := mentionedPath(dir, cwd, prefix, name)
		if !ok {
			continue
		}
		pair := files[path]
		if len(pair) == 0 {
			continue
		}
		valid := true
		for _, p := range pair {
			if !wire.ValidWritePath(p) || !filepath.IsLocal(p) || checkInside(root, p) != nil {
				valid = false
				break
			}
		}
		if !valid {
			continue
		}
		spec := append([]string{base, "--"}, pair...)
		out, cut, err := g.Run(ctx, root, min(perFile, total), append(args, spec...)...)
		if err != nil {
			return "", nil, err
		}
		// A rename may have turned into two independent changes between
		// the list and the read. Only keep one complete, ordinary file diff.
		if cut || !bytes.HasPrefix(out, []byte("diff --git ")) || bytes.Contains(out, []byte("\ndiff --git ")) || !utf8.Valid(out) || bytes.IndexByte(out, 0) >= 0 {
			continue
		}
		patches[name] = string(out)
		total -= len(out)
	}
	return base, patches, nil
}

// Resolve against the session directory, even in a nested project.
// Git paths are relative to the repository and literal (Git.Run).
func mentionedPath(dir, cwd, prefix, name string) (string, bool) {
	if !wire.ValidWritePath(name) {
		return "", false
	}
	rel := name
	if filepath.IsAbs(name) {
		var err error
		rel, err = filepath.Rel(dir, name)
		if err != nil || !filepath.IsLocal(rel) {
			rel, err = filepath.Rel(cwd, name)
			if err != nil {
				return "", false
			}
		}
	}
	if !filepath.IsLocal(rel) || filepath.Clean(rel) == "." {
		return "", false
	}
	return filepath.Join(prefix, rel), true
}

// --name-status -z has two names for a rename. Git needs both in the
// pathspec to show the move rather than just the new or deleted file.
func changedPaths(raw []byte) map[string][]string {
	paths := map[string][]string{}
	fields := strings.Split(string(raw), "\x00")
	for len(fields) > 1 {
		status := fields[0]
		fields = fields[1:]
		n := 1
		if strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C") {
			n = 2
		}
		if len(fields) <= n {
			return nil
		}
		pair := fields[:n]
		fields = fields[n:]
		for _, name := range pair {
			paths[name] = pair
		}
	}
	return paths
}
