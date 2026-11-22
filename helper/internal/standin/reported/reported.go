// Package reported holds the version a stand-in agent reports, which the e2e
// host sets per agent and the stand-in reads when it is asked for
// --version. It lives in a package of its own so the host can use it without
// linking the stand-in's code.
package reported

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
)

// version is major.minor.patch with an optional pre-release suffix.
var version = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9.]+)?$`)

// agents are the names a stand-in runs as.
var agents = map[string]bool{"omp": true, "opencode": true}

// Path is the file under home that holds the version agent reports.
func Path(home, agent string) string {
	return filepath.Join(home, ".togo-standin-version", agent)
}

// Read returns the version set for agent under home, or def when none is set
// or the file does not hold a version.
func Read(home, agent, def string) string {
	b, err := os.ReadFile(Path(home, agent))
	if err != nil || !version.Match(b) {
		return def
	}
	return string(b)
}

// Write sets the version agent reports; an empty v clears it. It refuses a
// string that is not a version, and an agent that is not one of the stand-in's.
func Write(home, agent, v string) error {
	if !agents[agent] {
		return errors.New("reported: no stand-in runs as " + agent)
	}
	if v == "" {
		if err := os.Remove(Path(home, agent)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if !version.MatchString(v) {
		return errors.New("reported: " + v + " is not a version such as 20.1.0")
	}
	if err := os.MkdirAll(filepath.Dir(Path(home, agent)), 0o700); err != nil {
		return err
	}
	return os.WriteFile(Path(home, agent), []byte(v), 0o600)
}
