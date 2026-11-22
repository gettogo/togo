package e2ehost

import (
	"errors"
	"os"
	"time"

	"github.com/gettogo/togo/helper/internal/standin/reported"
)

// setReportedVersion makes the stand-in report version as agent from now
// on, and an empty version the default again. It applies to the agent name
// for the whole host: the helper reads a program's version once and keeps it
// per binary, so the stand-in binary's modification time is moved when the
// version changes, which makes the next session ask again. Sessions already
// started keep what they read. Only omp and opencode have a stand-in; for
// any other agent a version is refused, and so is none being set.
func (h *Host) setReportedVersion(agent, version string) error {
	if version == "" && (agent != "omp" && agent != "opencode") {
		return nil
	}
	if agent != "omp" && agent != "opencode" {
		return errors.New("version needs an omp or opencode session")
	}
	h.versionMu.Lock()
	defer h.versionMu.Unlock()
	if reported.Read(h.stage.Home, agent, "") == version {
		return nil
	}
	if err := reported.Write(h.stage.Home, agent, version); err != nil {
		return err
	}
	bin := h.stage.BinDir + "/togo-standin"
	if _, err := os.Stat(bin); err != nil {
		return nil // no stand-in is linked; nothing reads the version
	}
	now := time.Now()
	return os.Chtimes(bin, now, now)
}
