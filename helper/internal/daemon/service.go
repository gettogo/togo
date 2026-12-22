package daemon

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Label is the launchd job label and the reverse-DNS name of the service.
const Label = "dev.togoapp.togo"

const systemdUnit = "togo.service"

// Runner executes one service-manager command. Install and uninstall go
// through it so tests never reach the real launchctl or systemctl.
type Runner func(ctx context.Context, argv []string) error

// Manager names the per-user service manager a Service targets.
type Manager int

const (
	// Launchd is the macOS per-user LaunchAgent.
	Launchd Manager = iota
	// Systemd is a systemd user unit.
	Systemd
)

// Service installs `togo daemon` as a per-user service. Every path it writes
// is under Home; nothing needs root.
type Service struct {
	Manager Manager
	// Home is the user's home directory.
	Home string
	// TogoHome is passed to the daemon and holds its log.
	TogoHome string
	// Exe is the absolute path of the togo binary the service runs. The
	// service file names StableExecutable(Exe), so a Homebrew upgrade that
	// deletes the old version's directory leaves it pointing at the new one.
	Exe string
	UID int
	Run Runner
}

// Status reports whether the service file is present and whether the
// service manager has the job loaded.
type Status struct {
	Path      string
	Installed bool
	Loaded    bool
	// Legacy is set when the only service file is one an earlier build
	// wrote under a retired label; Install replaces it.
	Legacy bool
}

// Path returns the service file the manager reads.
func (s Service) Path() string {
	if s.Manager == Systemd {
		return filepath.Join(s.Home, ".config", "systemd", "user", systemdUnit)
	}
	return s.launchAgentPath(Label)
}

func (s Service) launchAgentPath(label string) string {
	return filepath.Join(s.Home, "Library", "LaunchAgents", label+".plist")
}

func (s Service) logPath() string {
	return filepath.Join(s.TogoHome, "log", "daemon.log")
}

func (s Service) domain() string {
	return "gui/" + strconv.Itoa(s.UID)
}

// Install writes the service file and loads it. Running it again replaces
// the file and reloads the job, so a moved binary can be picked up.
func (s Service) Install(ctx context.Context) error {
	if !filepath.IsAbs(s.Exe) || !filepath.IsAbs(s.Home) || !filepath.IsAbs(s.TogoHome) {
		return errors.New("service install: binary, home and TOGO_HOME must be absolute paths")
	}
	if err := os.MkdirAll(filepath.Dir(s.logPath()), 0o700); err != nil {
		return fmt.Errorf("service log directory: %w", err)
	}
	content, err := s.render()
	if err != nil {
		return err
	}
	if err := s.retireLegacy(ctx); err != nil {
		return err
	}
	if s.Manager == Launchd && s.loaded(ctx) {
		// bootstrap refuses a label that is already loaded.
		if err := s.Run(ctx, []string{"launchctl", "bootout", s.domain() + "/" + Label}); err != nil {
			return fmt.Errorf("launchctl bootout: %w", err)
		}
	}
	if err := writeFile0644(s.Path(), content); err != nil {
		return err
	}
	if s.Manager == Systemd {
		if err := s.Run(ctx, []string{"systemctl", "--user", "daemon-reload"}); err != nil {
			return fmt.Errorf("systemctl daemon-reload: %w", err)
		}
		if err := s.Run(ctx, []string{"systemctl", "--user", "enable", systemdUnit}); err != nil {
			return fmt.Errorf("systemctl enable: %w", err)
		}
		// restart rather than start, so a reinstall runs the new binary.
		if err := s.Run(ctx, []string{"systemctl", "--user", "restart", systemdUnit}); err != nil {
			return fmt.Errorf("systemctl restart: %w", err)
		}
		s.afterInstall(ctx)
		return nil
	}
	if err := s.Run(ctx, []string{"launchctl", "bootstrap", s.domain(), s.Path()}); err != nil {
		return fmt.Errorf("launchctl bootstrap: %w", err)
	}
	return nil
}

// ErrNotInstalled is returned by Rewrite when there is no service file.
var ErrNotInstalled = errors.New("service is not installed")

// Rewrite replaces an installed service file whose text is no longer what
// this helper writes, without stopping a running daemon. systemd reads the
// unit again (daemon-reload) and keeps the running service as it is. launchd
// keeps its loaded job: it is reloaded only when the old file named a
// program that is not there, because then the job owns no running daemon;
// otherwise the new file takes effect the next time the job is loaded.
// Nothing is done when the file is already current.
func (s Service) Rewrite(ctx context.Context) error {
	have, err := os.ReadFile(s.Path())
	if errors.Is(err, os.ErrNotExist) {
		return ErrNotInstalled
	}
	if err != nil {
		return err
	}
	want, err := s.render()
	if err != nil {
		return err
	}
	if string(have) == string(want) {
		return nil
	}
	prev, _ := s.BinaryFinding()
	if err := writeFile0644(s.Path(), want); err != nil {
		return err
	}
	if s.Manager == Systemd {
		if err := s.Run(ctx, []string{"systemctl", "--user", "daemon-reload"}); err != nil {
			return fmt.Errorf("systemctl daemon-reload: %w", err)
		}
		return nil
	}
	if prev.Kind == BinaryMissing && s.loaded(ctx) {
		if err := s.Run(ctx, []string{"launchctl", "bootout", s.domain() + "/" + Label}); err != nil {
			return fmt.Errorf("launchctl bootout: %w", err)
		}
		if err := s.Run(ctx, []string{"launchctl", "bootstrap", s.domain(), s.Path()}); err != nil {
			return fmt.Errorf("launchctl bootstrap: %w", err)
		}
	}
	return nil
}

// Refresh rewrites an installed systemd unit whose text is no longer what
// this helper writes, and has systemd read it again, without restarting
// the service. A helper restart runs it first, so a unit written by an older
// helper (which let systemd end the sessions with the daemon) is
// replaced before the daemon stops. Nothing is done for launchd, for a
// service that is not installed, or when the unit is already current.
func (s Service) Refresh(ctx context.Context) error {
	if s.Manager != Systemd {
		return nil
	}
	if err := s.Rewrite(ctx); err != nil && !errors.Is(err, ErrNotInstalled) {
		return err
	}
	return nil
}

// Uninstall stops the job and removes the service file. It touches no
// other file, and returns nil when the service was never installed. A
// service left under a retired label is removed too.
func (s Service) Uninstall(ctx context.Context) error {
	if err := s.retireLegacy(ctx); err != nil {
		return err
	}
	if _, err := os.Lstat(s.Path()); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	switch {
	case s.Manager == Systemd:
		// An enabled unit that is not running still has its wants symlink,
		// so disable runs whatever the active state; it is idempotent.
		if err := s.Run(ctx, []string{"systemctl", "--user", "disable", "--now", systemdUnit}); err != nil {
			return fmt.Errorf("systemctl disable: %w", err)
		}
	case s.loaded(ctx):
		if err := s.Run(ctx, []string{"launchctl", "bootout", s.domain() + "/" + Label}); err != nil {
			return fmt.Errorf("launchctl bootout: %w", err)
		}
	}
	if err := os.Remove(s.Path()); err != nil {
		return fmt.Errorf("remove service file: %w", err)
	}
	if s.Manager == Systemd {
		if err := s.Run(ctx, []string{"systemctl", "--user", "daemon-reload"}); err != nil {
			return fmt.Errorf("systemctl daemon-reload: %w", err)
		}
	}
	return nil
}

// Start asks the service manager to start the job if it is not running. It
// does not touch a running job and does not wait for the daemon to come up.
// Launchd's kickstart also starts a job whose last run exited, which
// launchd's own KeepAlive will not do after a successful exit.
func (s Service) Start(ctx context.Context) error {
	if s.Manager == Systemd {
		return s.Run(ctx, []string{"systemctl", "--user", "start", systemdUnit})
	}
	return s.Run(ctx, []string{"launchctl", "kickstart", s.domain() + "/" + Label})
}

// Managed reports whether the service manager owns the daemon for s.TogoHome:
// the service file is installed for that TOGO_HOME and the manager has the
// job loaded. A systemd unit counts without being active: it is not for the
// moment between a daemon's exit and its restart, and a daemon started
// outside it then would keep systemd's own from running. A daemon started while Managed is true must be started through
// Start, so it stays under the manager's supervision. A service installed
// for another TOGO_HOME runs a different daemon and is not touched.
func (s Service) Managed(ctx context.Context) bool {
	st, err := s.Status(ctx)
	if err != nil || !st.Installed || st.Legacy || (!st.Loaded && s.Manager != Systemd) {
		return false
	}
	data, err := os.ReadFile(st.Path)
	if err != nil {
		return false
	}
	var needle string
	if s.Manager == Systemd {
		needle = systemdQuote("TOGO_HOME=" + s.TogoHome)
	} else {
		var b bytes.Buffer
		if xml.EscapeText(&b, []byte(s.TogoHome)) != nil {
			return false
		}
		needle = "<string>" + b.String() + "</string>"
	}
	return bytes.Contains(data, []byte(needle))
}

// Status reports the installed and loaded state without changing either.
func (s Service) Status(ctx context.Context) (Status, error) {
	st := Status{Path: s.Path()}
	_, err := os.Lstat(st.Path)
	switch {
	case err == nil:
		st.Installed = true
	case !errors.Is(err, os.ErrNotExist):
		return st, fmt.Errorf("service file: %w", err)
	}
	if !st.Installed {
		if label, ok := s.legacyInstalled(); ok {
			return Status{Path: s.launchAgentPath(label), Installed: true, Loaded: s.launchdLoaded(ctx, label), Legacy: true}, nil
		}
	}
	st.Loaded = s.loaded(ctx)
	return st, nil
}

// loaded asks the manager about the job; any failure, including the job
// being unknown, counts as not loaded.
func (s Service) loaded(ctx context.Context) bool {
	if s.Manager == Systemd {
		return s.Run(ctx, []string{"systemctl", "--user", "is-active", "--quiet", systemdUnit}) == nil
	}
	return s.launchdLoaded(ctx, Label)
}

func (s Service) launchdLoaded(ctx context.Context, label string) bool {
	return s.Run(ctx, []string{"launchctl", "print", s.domain() + "/" + label}) == nil
}

// render writes the service definition. Both managers start the daemon
// again after it exits with ExitUpgrade: launchd because the exit is not
// successful, systemd because Restart=on-failure covers any non-zero status.
func (s Service) render() ([]byte, error) {
	exe := StableExecutable(s.Exe)
	if s.Manager == Systemd {
		return []byte(renderUnit(exe, s.TogoHome)), nil
	}
	return renderPlist(exe, s.TogoHome, s.logPath())
}

func renderPlist(exe, togoHome, logPath string) ([]byte, error) {
	esc := func(v string) (string, error) {
		var b bytes.Buffer
		if err := xml.EscapeText(&b, []byte(v)); err != nil {
			return "", fmt.Errorf("plist value: %w", err)
		}
		return b.String(), nil
	}
	var vals [3]string
	for i, v := range []string{exe, togoHome, logPath} {
		e, err := esc(v)
		if err != nil {
			return nil, err
		}
		vals[i] = e
	}
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + Label + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + vals[0] + `</string>
		<string>daemon</string>
	</array>
	<key>EnvironmentVariables</key>
	<dict>
		<key>TOGO_HOME</key>
		<string>` + vals[1] + `</string>
	</dict>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>StandardOutPath</key>
	<string>` + vals[2] + `</string>
	<key>StandardErrorPath</key>
	<string>` + vals[2] + `</string>
</dict>
</plist>
`), nil
}

// renderUnit writes the systemd unit. KillMode=process: the tmux server and
// the agents the daemon starts live in the unit's control group, and by
// default systemd kills the whole group when the unit stops or restarts,
// which would end every session whenever the helper restarts or updates.
// With process only the daemon is stopped; the sessions keep running and
// the next daemon finds them.
func renderUnit(exe, togoHome string) string {
	return `[Unit]
Description=Togo helper daemon

[Service]
ExecStart=` + systemdQuote(exe) + ` daemon
Environment=` + systemdQuote("TOGO_HOME="+togoHome) + `
Restart=on-failure
KillMode=process

[Install]
WantedBy=default.target
`
}

// systemdQuote double-quotes v for a unit file, where backslash and quote
// are escapes, % starts a specifier and $ starts a variable.
func systemdQuote(v string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`)
	return `"` + r.Replace(v) + `"`
}

// writeFile0644 replaces path atomically with a world-readable file, the
// mode launchd and systemd expect for a user's service definitions.
func writeFile0644(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("service directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".togo-*")
	if err != nil {
		return fmt.Errorf("service file: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("service file: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return fmt.Errorf("service file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("service file: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("service file: %w", err)
	}
	return nil
}
