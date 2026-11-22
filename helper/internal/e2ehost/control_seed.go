package e2ehost

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gettogo/togo/helper/internal/standin/ctl"
)

// seedWait bounds how long /agent/seed waits for the stand-in to write.
const seedWait = 20 * time.Second

// agentSeed has the session's stand-in write turns earlier turns into its
// conversation at once, before the app opens it: a long history to scroll.
// It answers when the turns are on disk.
func (c *control) agentSeed(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Session string `json:"session"`
		Turns   int    `json:"turns"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	if !sessionID.MatchString(in.Session) {
		fail(w, http.StatusBadRequest, errors.New("session must be a session id"))
		return
	}
	if in.Turns < 1 || in.Turns > ctl.MaxSeedTurns {
		fail(w, http.StatusBadRequest, errors.New("turns must be 1 to 40"))
		return
	}
	var listed struct {
		Sessions []struct {
			ID string `json:"id"`
		} `json:"sessions"`
	}
	if err := c.h.run.Call(r.Context(), "session.list", map[string]any{}, &listed); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	known := false
	for _, s := range listed.Sessions {
		known = known || s.ID == in.Session
	}
	if !known {
		fail(w, http.StatusNotFound, errors.New("no such session"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), seedWait)
	defer cancel()
	if err := ctl.RequestSeed(ctx, c.h.stage.Home, in.Session, in.Turns); err != nil {
		fail(w, http.StatusGatewayTimeout, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"ok": true, "turns": in.Turns})
}
