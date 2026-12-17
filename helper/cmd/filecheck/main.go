// Command filecheck ratchets the size of Go files under helper/: any file
// over the 500-line limit must appear in scripts/file-size-allowlist.txt with
// the line count it has now. Files may shrink, never grow. A listed file that
// drops under the limit (or disappears) must leave the list. Run by make lint:
//
//	cd helper && go run ./cmd/filecheck
//
// The -root and -list flags exist so the test can point the check at
// throwaway fixtures; by default they address the real tree and list.
//
// The baseline list was generated once from the real tree:
//
//	find helper -name '*.go' -exec wc -l {} + | awk '$2 != "total" && $1 > 500 { print $1, $2 }' | sort -k2
//
// and is kept shrink-only by this check.
package main

import (
	"bufio"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// limit is the maximum number of lines a helper Go file may have without
// being listed in the allowlist.
const limit = 500

func main() {
	root := flag.String("root", "..", "repo root (the tree helper/ lives in)")
	list := flag.String("list", "../scripts/file-size-allowlist.txt", "allowlist file path")
	flag.Parse()

	if err := run(*root, *list); err != nil {
		fmt.Fprintln(os.Stderr, "filecheck:", err)
		os.Exit(1)
	}
}

// run walks helper/ under root and checks every Go file against the
// allowlist, reporting every violation found.
func run(root, list string) error {
	listed, err := readList(list)
	if err != nil {
		return err
	}

	helperDir := filepath.Join(root, "helper")
	var violations []string

	err = filepath.WalkDir(helperDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)

		lines, err := countLines(path)
		if err != nil {
			return err
		}

		allowed, ok := listed[rel]
		switch {
		case ok && lines > limit && lines > allowed:
			violations = append(violations, fmt.Sprintf(
				"over the limit and grown: %s has %d lines, listed at %d", rel, lines, allowed))
		case ok && lines > limit:
			// Shrink-only: at or under the listed count is fine.
		case ok && lines <= limit:
			violations = append(violations, fmt.Sprintf(
				"must leave the list: %s %d lines", rel, lines))
		case lines > limit:
			violations = append(violations, fmt.Sprintf(
				"over the limit: %s %d lines", rel, lines))
		}
		return nil
	})
	if err != nil {
		return err
	}

	for _, rel := range slices.Sorted(maps.Keys(listed)) {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); errors.Is(err, fs.ErrNotExist) {
			violations = append(violations, "listed file is gone: "+rel)
		}
	}

	if len(violations) > 0 {
		sort.Strings(violations)
		return errors.New(strings.Join(violations, "\n"))
	}
	return nil
}

// readList parses the allowlist: one "<count> <path>" per line, comments and
// blank lines ignored.
func readList(path string) (map[string]int, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	listed := make(map[string]int)
	sc := bufio.NewScanner(f)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, fmt.Errorf("%s:%d: want \"<count> <path>\", got %q", path, lineNo, line)
		}
		count, err := strconv.Atoi(fields[0])
		if err != nil {
			return nil, fmt.Errorf("%s:%d: bad count %q: %w", path, lineNo, fields[0], err)
		}
		listed[fields[1]] = count
	}
	return listed, sc.Err()
}

// countLines counts the lines in a file, matching wc -l: it counts newline
// characters, so a final line without a trailing newline is not counted.
func countLines(path string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	data, err := io.ReadAll(f)
	if err != nil {
		return 0, err
	}
	return bytes.Count(data, []byte{'\n'}), nil
}
