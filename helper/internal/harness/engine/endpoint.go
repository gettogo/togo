package engine

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/harness/spec"
	"github.com/gettogo/togo/helper/internal/session"
)

// maxSocketPath keeps a unix socket path within sun_path (104 bytes on
// macOS, with room for the terminator).
const maxSocketPath = 100

// endpoints holds the address the helper picked for each session's live
// harness API: a loopback port or a unix socket under TOGO_HOME. Addresses
// never come from adapter files.
type endpoints struct {
	mu   sync.Mutex
	byID map[string]endpoint
	// argv is the command line a relaunch restarted a session's agent
	// with, by session id: the session keeps the one it was created with,
	// but the mappers read the agent that runs (OpenCode 2.x's --session).
	argv map[string][]string
	// relaunching marks a relaunch under way: the launch it makes keeps
	// argv; any other launch (a restore) starts the agent as created.
	relaunching map[string]bool
}

// noteRelaunch keeps the argv a session's agent was restarted with.
func (e *Engine) noteRelaunch(id string, argv []string) {
	e.eps.mu.Lock()
	defer e.eps.mu.Unlock()
	if e.eps.argv == nil {
		e.eps.argv = map[string][]string{}
	}
	e.eps.argv[id] = append([]string(nil), argv...)
	if e.eps.relaunching == nil {
		e.eps.relaunching = map[string]bool{}
	}
	e.eps.relaunching[id] = true
}

// launched is told of every launch with an endpoint: one a relaunch made
// keeps its argv, any other drops it.
func (e *Engine) launched(id string) {
	e.eps.mu.Lock()
	defer e.eps.mu.Unlock()
	if !e.eps.relaunching[id] {
		delete(e.eps.argv, id)
	}
	delete(e.eps.relaunching, id)
}

// dropRelaunch forgets a relaunch's argv.
func (e *Engine) dropRelaunch(id string) {
	e.eps.mu.Lock()
	defer e.eps.mu.Unlock()
	delete(e.eps.argv, id)
	delete(e.eps.relaunching, id)
}

// relaunchedArgv returns the argv a relaunch restarted the session with.
func (e *Engine) relaunchedArgv(id string) ([]string, bool) {
	e.eps.mu.Lock()
	defer e.eps.mu.Unlock()
	a, ok := e.eps.argv[id]
	return a, ok
}

type endpoint struct {
	kind   string
	port   int
	socket string
	// envName and password are the harness's server password, when its
	// adapter declares one; user is the Basic auth user name.
	envName, password, user      string
	adapter, version, generation string
	recovered                    bool
}

// auth is the Authorization header the helper sends, or "".
func (ep endpoint) auth() string {
	if ep.password == "" {
		return ""
	}
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(ep.user+":"+ep.password))
}

// newPassword is a random server password, 32 hex characters.
func newPassword() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func (ep endpoint) url() string {
	switch ep.kind {
	case spec.EndpointHTTP:
		return "http://127.0.0.1:" + strconv.Itoa(ep.port)
	case spec.EndpointUnix:
		return "unix://" + ep.socket
	}
	return ""
}

// EndpointArgs renders the launch args of the adapter serving agentID for
// one run of the session, picking its port or socket. It suits
// session.EndpointArgs; it returns nil when the adapter declares no
// endpoint or the address cannot be picked.
func (e *Engine) EndpointArgs(agentID, sessionID, dir string) []string {
	if _, err := session.ValidateID(sessionID); err != nil {
		return nil
	}
	a := e.adapterFor(e.launching, agentID, nil, e.gateEnv())
	if a == nil || a.Endpoint == nil {
		return nil
	}
	gate := e.gate.check(e.launching, a, e.gateEnv())
	if !gate.ok && strings.HasPrefix(gate.reason, "version ") {
		// Launch flags belong to the versions the adapter knows: OpenCode
		// 2.x refuses 1.x's --port and exits (seen live after it updated
		// itself), so a harness outside the range starts plain.
		e.cfg.Logf("harness: %s starts without its endpoint: version outside the adapter's range", a.Adapter.Adapter)
		return nil
	}
	unlock, err := e.endpointOps.lockUntil(e.launching, sessionID)
	if err != nil {
		// The helper stops: which adapter fits was not settled, so the
		// harness starts plain.
		return nil
	}
	defer unlock()
	e.eps.mu.Lock()
	previous, hadPrevious := e.eps.byID[sessionID]
	e.eps.mu.Unlock()
	if current, err := e.readEndpointRecord(sessionID); err == nil && hadPrevious && previous.generation != current.Generation {
		e.cfg.Logf("harness: %s starts without its endpoint: instance was replaced", a.Adapter.Adapter)
		return nil
	}
	e.retireEndpoint(sessionID)
	ep := endpoint{kind: a.Endpoint.Kind, adapter: a.Adapter.Adapter, version: gate.version, generation: randomEpoch()}
	switch ep.kind {
	case spec.EndpointHTTP:
		port, err := freePort()
		if err != nil {
			e.cfg.Logf("harness: no free port for %s: %v", a.Adapter.Adapter, err)
			return nil
		}
		ep.port = port
		if name := a.Endpoint.PasswordEnv; name != "" {
			pw, err := newPassword()
			if err != nil {
				return nil
			}
			ep.envName, ep.password, ep.user = name, pw, a.Endpoint.Username
		}
	case spec.EndpointUnix:
		if e.cfg.TogoHome == "" {
			e.cfg.Logf("harness: %s starts without its endpoint: no Togo folder", a.Adapter.Adapter)
			return nil
		}
		dir := filepath.Join(e.cfg.TogoHome, "run", "harness")
		if err := os.MkdirAll(dir, 0o700); err != nil || os.Chmod(dir, 0o700) != nil {
			e.cfg.Logf("harness: %s starts without its endpoint: socket folder: %v", a.Adapter.Adapter, err)
			return nil
		}
		ep.socket = filepath.Join(dir, sessionID+".sock")
		if len(ep.socket) > maxSocketPath {
			e.cfg.Logf("harness: socket path too long for %s", a.Adapter.Adapter)
			return nil
		}
		if _, err := os.Lstat(ep.socket); !os.IsNotExist(err) {
			e.cfg.Logf("harness: %s starts without its endpoint: socket is not available", a.Adapter.Adapter)
			return nil
		}
	default:
		return nil
	}
	data := map[string]any{"port": strconv.Itoa(ep.port), "socket": ep.socket, "session": sessionID}
	out := make([]string, 0, len(a.Endpoint.LaunchArgs))
	for _, arg := range a.Endpoint.LaunchArgs {
		r, err := Render(arg, data)
		if err != nil {
			e.cfg.Logf("harness: %s starts without its endpoint: launch args: %v", a.Adapter.Adapter, err)
			return nil
		}
		out = append(out, r)
	}
	if len(a.Endpoint.Server) > 0 {
		// The harness joins a server the helper starts first (Codex
		// app-server); without a healthy server it starts on its own.
		if err := e.startServer(a, sessionID, dir, ep, data); err != nil {
			e.cfg.Logf("harness: %s server for %s: %v", a.Adapter.Adapter, sessionID, err)
			return nil
		}
	}
	if err := e.saveEndpoint(sessionID, dir, ep); err != nil {
		e.cleanupFailedEndpoint(sessionID, ep)
		e.cfg.Logf("harness: %s starts without its endpoint: recovery metadata could not be saved", a.Adapter.Adapter)
		return nil
	}
	e.eps.mu.Lock()
	if e.eps.byID == nil {
		e.eps.byID = map[string]endpoint{}
	}
	e.eps.byID[sessionID] = ep
	e.eps.mu.Unlock()
	e.openLaunchStream(a, sessionID, ep)
	e.launched(sessionID)
	e.restart(sessionID)
	return out
}

// restart drops the session's adapter state after its harness got a new
// endpoint (a relaunch: OpenCode 2.x resumes by restarting, on a new port
// and password). The next request starts it again on the new address, its
// feeds and mapper reading the new run; open chats are closed and reopen.
func (e *Engine) restart(id string) {
	e.mu.Lock()
	s := e.sessions[id]
	e.mu.Unlock()
	if s == nil {
		return
	}
	if s.relaunching.Load() {
		// EndpointArgs returns before RespawnPane. From here, even the
		// first hook from the new process must wait for its own reader.
		// Keep the old readers intact in case the respawn fails.
		s.declareHookReaders(source.Hooks.ExpectReplacement)
		s.restartPending.Store(true)
		return
	}
	e.replaceEndpoint(s)
}

type carriedChat struct {
	asksSeen map[string]askSeen
	subs     []harness.Subscriber
	queue    []queued
	conv     string
}

// Move the subscribers and queue in the same step that removes the old
// session. A caller looking the session up sees one owner or the other.
func (e *Engine) replaceEndpoint(s *sess) {
	id := s.id
	s.mu.Lock()
	if len(s.queue) > 0 && s.conv == "" && s.queueConv == "" {
		// No old conversation to compare with the new mapper's first record.
		s.withdrawUnconfirmedLocked()
	}
	e.mu.Lock()
	if e.sessions[id] != s {
		e.mu.Unlock()
		s.mu.Unlock()
		return
	}
	delete(e.sessions, id)
	chat := carriedChat{queue: s.queue}
	// The new endpoint can start numbering its requests at one again.
	// Keep the numbers even when no chat is open. Only the new session
	// writes this map, and it needs no text from the old requests.
	if len(s.asksSeen) > 0 {
		chat.asksSeen = make(map[string]askSeen, len(s.asksSeen))
		for id := range s.asksSeen {
			chat.asksSeen[id] = askSeen{closed: true, reused: true}
		}
	}
	for sub := range s.subs {
		chat.subs = append(chat.subs, sub)
	}
	conv := s.conv
	if len(chat.queue) > 0 {
		if s.queueConv != "" {
			conv = s.queueConv
		}
		chat.conv = conv
		s.queue, s.queueConv = nil, ""
	}
	e.convCarry.put(id, conv)
	keep := len(chat.subs) > 0 || len(chat.queue) > 0
	if keep || len(chat.asksSeen) > 0 {
		if e.carried == nil {
			e.carried = map[string]carriedChat{}
		}
		e.carried[id] = chat
	}
	s.cancel()
	// No old reader can pick up these calls, and the replacement
	// cannot subscribe until we release the session lookup lock.
	pending := source.Hooks.FinishReplacement(id, true)
	e.mu.Unlock()
	s.mu.Unlock()
	s.stop()
	// Calls during respawn already notified the old session.
	if keep || pending {
		go func() {
			if next, err := e.sessionLater(id); err == nil {
				next.waitReady(next.ctx)
			}
		}()
	}
}

// endpointFor returns the address picked for a session, if any, or none
// when ctx ends first.
func (e *Engine) endpointFor(ctx context.Context, id string) (endpoint, bool) {
	unlock, err := e.endpointOps.lockUntil(ctx, id)
	if err != nil {
		return endpoint{}, false
	}
	defer unlock()
	e.eps.mu.Lock()
	ep, ok := e.eps.byID[id]
	e.eps.mu.Unlock()
	if ok {
		return ep, true
	}
	return e.restoreEndpoint(ctx, id)
}

// freePort asks the kernel for a free loopback port.
func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// EndpointEnv is the environment the harness needs for the endpoint
// EndpointArgs last picked for the session: its server password. It suits
// session.EndpointEnv.
func (e *Engine) EndpointEnv(sessionID string) map[string]string {
	ep, ok := e.endpointFor(e.launching, sessionID)
	if !ok || ep.envName == "" {
		return nil
	}
	return map[string]string{ep.envName: ep.password}
}

// gateEnv is the environment version commands run in.
func (e *Engine) gateEnv() harness.Env {
	env := harness.Env{Vars: map[string]string{}}
	if e.cfg.LoginPath != nil {
		ctx, cancel := context.WithTimeout(e.launching, 5*time.Second)
		env.Vars[source.VarPath] = e.cfg.LoginPath(ctx)
		cancel()
	}
	if e.cfg.LoginEnv != nil {
		ctx, cancel := context.WithTimeout(e.launching, 5*time.Second)
		env.Environ = e.cfg.LoginEnv(ctx)
		cancel()
	}
	return env
}

// adapterFor picks the adapter serving a session. When several match (one
// per major version of a harness, as OpenCode 1.x and 2.x), the one whose
// version range holds the installed harness wins, then one that serves it
// as a newer release. With none, or no version read, the first by id.
func (e *Engine) adapterFor(ctx context.Context, agent string, argv []string, env harness.Env) *adapter {
	var found []*adapter
	for _, id := range sortedIDs(e.adapters) {
		if a := e.adapters[id]; a.matches(agent, argv) {
			found = append(found, a)
		}
	}
	if len(found) == 0 {
		return nil
	}
	if len(found) > 1 {
		for _, exact := range []bool{true, false} {
			for _, a := range found {
				if r := e.gate.check(ctx, a, env); r.ok && r.newer != exact {
					return a
				}
			}
		}
	}
	return found[0]
}
