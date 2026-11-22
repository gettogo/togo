package e2ehost

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/standin/answers"
)

// control is the HTTP endpoint tests use to act on the staged helper. It
// listens on 127.0.0.1 only and wants a bearer token on every request.
type control struct {
	h     *Host
	ln    net.Listener
	srv   *http.Server
	token string
}

func (c *control) url() string { return "http://" + c.ln.Addr().String() }

func (c *control) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if c.srv.Shutdown(ctx) != nil {
		c.srv.Close()
	}
}

func listenControl(h *Host) (*control, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	var tok [24]byte
	if _, err := rand.Read(tok[:]); err != nil {
		ln.Close()
		return nil, err
	}
	c := &control{h: h, ln: ln, token: hex.EncodeToString(tok[:])}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", c.health)
	mux.HandleFunc("POST /helper/restart", c.restart)
	mux.HandleFunc("GET /pane", c.pane)
	mux.HandleFunc("POST /session", c.session)
	mux.HandleFunc("POST /agent/type", c.agentType)
	mux.HandleFunc("POST /agent/exit", c.agentExit)
	mux.HandleFunc("POST /agent/seed", c.agentSeed)
	mux.HandleFunc("GET /agent/answers", c.agentAnswers)
	mux.HandleFunc("GET /sessions", c.sessions)
	mux.HandleFunc("GET /approvals", c.approvals)
	mux.HandleFunc("POST /stop", c.stop)
	c.srv = &http.Server{Handler: c.auth(mux), ReadHeaderTimeout: 10 * time.Second}
	go c.srv.Serve(ln)
	return c, nil
}

func (c *control) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(got), []byte(c.token)) != 1 {
			reply(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}

func fail(w http.ResponseWriter, status int, err error) {
	reply(w, status, map[string]any{"error": err.Error()})
}

func (c *control) health(w http.ResponseWriter, r *http.Request) {
	reply(w, http.StatusOK, map[string]any{"ok": true})
}

// restart runs the staged `togo daemon restart`, which returns once a daemon
// runs again, then proves the helper answers.
func (c *control) restart(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	cmd, err := c.h.run.Togo(ctx, "daemon", "restart")
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		fail(w, http.StatusInternalServerError, errors.New("daemon restart: "+err.Error()+": "+strings.TrimSpace(string(out))))
		return
	}
	if err := c.h.run.Call(ctx, "hello", nil, nil); err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"ok": true})
}

var sessionID = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,63}$`)

// pane returns the visible text of a session's pane and its copy-mode flag.
func (c *control) pane(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("session")
	if !sessionID.MatchString(id) {
		fail(w, http.StatusBadRequest, errors.New("session must be a session id"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	// "=id:" names the session exactly (no prefix match) and its active pane.
	target := "=" + id + ":"
	run := func(args ...string) (string, error) {
		cmd, err := c.h.run.Tmux(ctx, args...)
		if err != nil {
			return "", err
		}
		out, err := cmd.Output()
		return string(out), err
	}
	mode, err := run("display-message", "-p", "-t", target, "#{pane_in_mode}")
	if err != nil {
		fail(w, http.StatusNotFound, errors.New("no such session pane"))
		return
	}
	text, err := run("capture-pane", "-p", "-t", target)
	if err != nil {
		fail(w, http.StatusNotFound, errors.New("no such session pane"))
		return
	}
	inMode, _ := strconv.Atoi(strings.TrimSpace(mode))
	reply(w, http.StatusOK, map[string]any{"text": text, "inMode": inMode})
}

// session creates a session through the staged helper.
func (c *control) session(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Agent string `json:"agent"`
		Name  string `json:"name"`
		Dir   string `json:"dir"`
		Muted bool   `json:"muted"`
		// Version is the version the stand-in reports as omp or opencode.
		Version string `json:"version"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	if err := c.h.setReportedVersion(in.Agent, in.Version); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	params := map[string]any{"agent": in.Agent, "cwd": in.Dir}
	if in.Agent == "" {
		params["agent"] = "shell"
	}
	if in.Dir == "" {
		params["cwd"] = c.h.stage.WorkDir
	}
	if in.Name != "" {
		params["name"] = in.Name
	}
	if in.Muted {
		params["muted"] = true
	}
	var created json.RawMessage
	if err := c.h.run.Call(r.Context(), "session.create", params, &created); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	var s struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(created, &s); err != nil || s.ID == "" {
		fail(w, http.StatusBadGateway, errors.New("the helper returned no session id"))
		return
	}
	reply(w, http.StatusOK, map[string]any{"id": s.ID, "session": created})
}

func (c *control) stop(w http.ResponseWriter, r *http.Request) {
	reply(w, http.StatusOK, map[string]any{"ok": true})
	c.h.requestStop()
}

// maxTyped bounds the text one /agent/type call sends.
const maxTyped = 1 << 16

// agentType types text into a session's terminal as someone at the desk
// would, with send-keys on the staged tmux server, and presses Enter after it
// when asked. Enter goes in its own call: some agents take a key that
// arrives with the text for part of it.
func (c *control) agentType(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Session string `json:"session"`
		Text    string `json:"text"`
		Enter   bool   `json:"enter"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*maxTyped)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	if !sessionID.MatchString(in.Session) {
		fail(w, http.StatusBadRequest, errors.New("session must be a session id"))
		return
	}
	if len(in.Text) > maxTyped || strings.ContainsRune(in.Text, 0) {
		fail(w, http.StatusBadRequest, errors.New("text is too long or holds a NUL"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	target := "=" + in.Session + ":"
	send := func(args ...string) error {
		cmd, err := c.h.run.Tmux(ctx, append([]string{"send-keys", "-t", target}, args...)...)
		if err != nil {
			return err
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			return errors.New(strings.TrimSpace(string(out)))
		}
		return nil
	}
	if in.Text != "" {
		if err := send("-l", "--", in.Text); err != nil {
			fail(w, http.StatusNotFound, err)
			return
		}
	}
	if in.Enter {
		if err := send("Enter"); err != nil {
			fail(w, http.StatusNotFound, err)
			return
		}
	}
	reply(w, http.StatusOK, map[string]any{"ok": true})
}

// agentAnswers lists what the session's stand-in agent was answered when it
// raised an approval or a question, oldest first.
func (c *control) agentAnswers(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("session")
	if !sessionID.MatchString(id) {
		fail(w, http.StatusBadRequest, errors.New("session must be a session id"))
		return
	}
	list, err := answers.Read(c.h.stage.Home, id)
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"answers": list})
}

// sessions lists the staged helper's sessions: id, name and agent of each.
func (c *control) sessions(w http.ResponseWriter, r *http.Request) {
	var listed struct {
		Sessions []struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			Agent string `json:"agent"`
		} `json:"sessions"`
	}
	if err := c.h.run.Call(r.Context(), "session.list", map[string]any{}, &listed); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	out := make([]map[string]string, 0, len(listed.Sessions))
	for _, s := range listed.Sessions {
		out = append(out, map[string]string{"id": s.ID, "name": s.Name, "agent": s.Agent})
	}
	reply(w, http.StatusOK, map[string]any{"sessions": out})
}

// approvals lists the staged helper's open approvals and questions: request
// id, session id and expiry (RFC 3339), which moves when the helper renews
// one that is still open.
func (c *control) approvals(w http.ResponseWriter, r *http.Request) {
	var listed struct {
		Approvals []struct {
			RequestID string     `json:"requestId"`
			SessionID *string    `json:"sessionId"`
			ExpiresAt *time.Time `json:"expiresAt"`
		} `json:"approvals"`
	}
	if err := c.h.run.Call(r.Context(), "approval.list", map[string]any{}, &listed); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	out := make([]map[string]any, 0, len(listed.Approvals))
	for _, a := range listed.Approvals {
		item := map[string]any{"id": a.RequestID, "session": nil, "expiresAt": a.ExpiresAt}
		if a.SessionID != nil {
			item["session"] = *a.SessionID
		}
		out = append(out, item)
	}
	reply(w, http.StatusOK, map[string]any{"approvals": out})
}
