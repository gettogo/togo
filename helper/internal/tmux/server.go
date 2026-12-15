package tmux

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ServerVersion reads the running server's version, which can differ
// from the client binary after an upgrade. An absent server returns "".
func (c *Client) ServerVersion(ctx context.Context) (string, error) {
	out, err := c.run(ctx, "display-message", "-p", "#{version}")
	if errors.Is(err, errNoServer) {
		return "", nil
	}
	return strings.TrimSpace(out), err
}

// ServerStarted returns when the server on the client's socket started.
// ok is false, with a nil error, when no server is running. It never starts
// a server: display-message needs one to answer.
func (c *Client) ServerStarted(ctx context.Context) (started time.Time, ok bool, err error) {
	out, err := c.run(ctx, "display-message", "-p", "#{start_time}")
	if errors.Is(err, errNoServer) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	secs, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil || secs <= 0 {
		return time.Time{}, false, fmt.Errorf("tmux: server start time %q is not a Unix time", strings.TrimSpace(out))
	}
	return time.Unix(secs, 0), true, nil
}

// SetServerOption sets a server option (set-option -s) on the server
// already running on the client's socket. With no server running it does
// nothing and returns nil: it never starts one.
func (c *Client) SetServerOption(ctx context.Context, key, value string) error {
	if err := checkOption(key, value); err != nil {
		return err
	}
	_, err := c.run(ctx, "set-option", "-s", escapeArg(key), escapeArg(value))
	if errors.Is(err, errNoServer) {
		return nil
	}
	return err
}

// RootBinding is one root-table key binding. An empty Cmd unbinds Key.
type RootBinding struct {
	Key string
	// Cmd is one tmux command in its text form.
	Cmd string
}

// BindRoot sets the root-table bindings (bind-key -n, or unbind-key -n for
// an empty Cmd) on the server already running on the client's socket, in
// one tmux invocation. With no server running it does nothing and returns
// nil.
func (c *Client) BindRoot(ctx context.Context, bindings []RootBinding) error {
	var args []string
	for _, b := range bindings {
		if len(args) > 0 {
			args = append(args, ";")
		}
		if b.Cmd == "" {
			args = append(args, "unbind-key", "-n", escapeArg(b.Key))
		} else {
			args = append(args, "bind-key", "-n", escapeArg(b.Key), escapeArg(b.Cmd))
		}
	}
	if len(args) == 0 {
		return nil
	}
	_, err := c.run(ctx, args...)
	if errors.Is(err, errNoServer) {
		return nil
	}
	return err
}

// KeyBinding is one key binding in a named key table.
type KeyBinding struct {
	Table string
	Key   string
	// Cmd is one tmux command in its text form.
	Cmd string
}

// BindKeys sets bindings (bind-key -T) on the server already running on the
// client's socket, in one tmux invocation. With no server running it does
// nothing and returns nil.
func (c *Client) BindKeys(ctx context.Context, bindings []KeyBinding) error {
	var args []string
	for _, b := range bindings {
		if len(args) > 0 {
			args = append(args, ";")
		}
		args = append(args, "bind-key", "-T", b.Table, escapeArg(b.Key), escapeArg(b.Cmd))
	}
	if len(args) == 0 {
		return nil
	}
	_, err := c.run(ctx, args...)
	if errors.Is(err, errNoServer) {
		return nil
	}
	return err
}

// UserKey reports the running server's tmux version and whether it has
// user key number n set to seq with a binding for it in every one of
// tables. With no server running the version is "" and bound is false,
// with a nil error. It never starts a server.
func (c *Client) UserKey(ctx context.Context, n int, seq string, tables []string) (version string, bound bool, err error) {
	key := "User" + strconv.Itoa(n)
	// Compare inside tmux. Older versions escape control bytes when
	// printing them, so show-options can print the same text for an
	// actual Escape byte and the literal characters \033.
	want := strings.NewReplacer("#", "##", ",", "#,", "}", "#}").Replace(seq)
	match := fmt.Sprintf("#{==:#{user-keys[%d]},%s}", n, want)
	args := []string{"display-message", "-p", "#{version}", ";", "display-message", "-p", escapeArg(match)}
	for _, t := range tables {
		args = append(args, ";", "list-keys", "-T", t)
	}
	out, err := c.run(ctx, args...)
	if errors.Is(err, errNoServer) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	lines := strings.Split(out, "\n")
	version = strings.TrimSpace(lines[0])
	if len(lines) < 2 || strings.TrimSpace(lines[1]) != "1" {
		return version, false, nil
	}
	has := map[string]bool{}
	for _, l := range lines[2:] {
		f := strings.Fields(l)
		for i := 0; i+2 < len(f); i++ {
			if f[i] == "-T" {
				if f[i+2] == key {
					has[f[i+1]] = true
				}
				break
			}
		}
	}
	for _, t := range tables {
		if !has[t] {
			return version, false, nil
		}
	}
	return version, true, nil
}
