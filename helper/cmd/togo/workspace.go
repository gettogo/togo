package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/daemon"
	"github.com/gettogo/togo/helper/internal/doctor"
	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/sockd"
	"github.com/gettogo/togo/helper/internal/wire"
	wsrpc "github.com/gettogo/togo/helper/internal/workspace/rpc"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// workspaceDrainWait bounds how long a stopping daemon gives commits and
// followers before it closes their streams. The daemon's later exit steps
// (exit.go) come after it, all within restartExitWait.
var workspaceDrainWait = 2 * time.Second

// workspaceOn reports whether the daemon serves the workspace stream.
func workspaceOn() bool { return os.Getenv(wsrpc.EnvSwitch) == "1" }

func workspaceDir(home string) string { return filepath.Join(home, "workspace") }

// openWorkspace opens the store for the daemon. IDs are random so they
// never repeat across restarts of the same file.
func openWorkspace(ctx context.Context, home string) (*store.Store, error) {
	return openWorkspaceWithAnswers(ctx, home, nil)
}

func openWorkspaceWithAnswers(ctx context.Context, home string, approvals *approval.Store) (*store.Store, error) {
	st, err := store.Open(ctx, store.Options{
		Dir: workspaceDir(home),
		Now: time.Now,
		NewID: func() string {
			b := make([]byte, 16)
			rand.Read(b)
			return hex.EncodeToString(b)
		},
	})
	if err != nil {
		return nil, err
	}
	// The daemon holds the lock. Reconcile prior claims before serving
	// commands, exposing the store or attaching a writer.
	var marked func(string) bool
	if approvals != nil {
		marked = approvals.AnswerMarked
	}
	_, err = st.RecoverAnswers(ctx, marked)
	if err == nil && approvals != nil {
		err = approvals.ReconcileWithdrawals(ctx, st.AnswerWithdrawn)
	}
	if err != nil {
		st.Close()
		return nil, err
	}
	return st, nil
}

// workspaceProblem says in a plain sentence why the store is unavailable.
func workspaceProblem(err error) string {
	switch {
	case errors.Is(err, store.ErrLocked):
		return "another togo process holds the workspace store"
	case errors.Is(err, store.ErrNewerSchema):
		return "the workspace store was written by a newer togo; update togo to use it"
	case errors.Is(err, store.ErrUnavailable):
		return "the workspace store cannot be written; check free disk space"
	}
	return "the workspace store could not be opened"
}

// workspaceDoctorCheck reports the store: where it is, its size and schema,
// and whether the daemon serves it, or a sentence saying why not.
func workspaceDoctorCheck(ctx context.Context, home string) doctor.Check {
	path := filepath.Join(workspaceDir(home), "workspace.db")
	c := doctor.Check{Name: "workspace", Status: doctor.StatusNote, Path: path}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		c.Detail = "no workspace store yet; the daemon creates it when the workspace is on"
		if !workspaceOn() {
			c.Fix = "start the daemon with " + wsrpc.EnvSwitch + "=1"
		}
		return c
	}
	if err != nil {
		c.Status, c.Detail = doctor.StatusWarn, "cannot read the workspace store at "+path
		return c
	}
	size := info.Size()
	if wal, err := os.Stat(path + "-wal"); err == nil {
		size += wal.Size()
	}
	schema, err := workspaceSchema(ctx, path)
	if err != nil {
		c.Status, c.Detail = doctor.StatusWarn, fmt.Sprintf("%s, %s; its schema cannot be read", path, sizeWords(size))
		return c
	}
	c.Version = fmt.Sprint(schema)
	c.Detail = fmt.Sprintf("%s, %s, schema %d; ", path, sizeWords(size), schema)
	switch served, running := workspaceServed(ctx, home); {
	case served:
		c.Status = doctor.StatusOK
		c.Detail += "the daemon serves it"
	case !running:
		c.Detail += "the daemon is not running"
	default:
		c.Detail += "the daemon does not serve it: the workspace is off or its store could not be opened (see log/daemon.log)"
	}
	return c
}

// workspaceSchema reads the store's schema version without writing to it
// and without its lock, which belongs to the daemon.
func workspaceSchema(ctx context.Context, path string) (int, error) {
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Opaque: url.PathEscape(path)}).String()+"?mode=ro")
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var v int
	err = db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&v)
	return v, err
}

// workspaceServed asks the daemon, as a workspace client would, whether it
// offers the stream.
func workspaceServed(ctx context.Context, home string) (served, running bool) {
	c, err := sockd.Dial(ctx, daemon.SocketPath(home))
	if err != nil {
		return false, false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	hello := `{"jsonrpc":"2.0","id":1,"method":"hello","params":{"protocol":1,"client":{"name":"togo-doctor","version":"0"},"capabilities":["` + wire.CapWorkspace + `"]}}`
	if rpc.WriteFrame(c, []byte(hello)) != nil {
		return false, true
	}
	payload, err := rpc.ReadFrame(c)
	if err != nil {
		return false, true
	}
	var reply struct {
		Result struct{ Capabilities []string } `json:"result"`
	}
	json.Unmarshal(payload, &reply)
	return slices.Contains(reply.Result.Capabilities, wire.CapWorkspace), true
}

func sizeWords(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}
