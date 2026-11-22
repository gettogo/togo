// Package ctl holds what the e2e host tells a stand-in agent through files
// under its HOME: how fast its clock runs, and a request to write a
// conversation's earlier turns. It is a package of its own so the host can
// use it without linking the stand-in's code.
package ctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Limits on what the host may ask.
const (
	// MaxSeedTurns bounds the turns one seed request writes.
	MaxSeedTurns = 40
	// MaxTimeScale bounds how much faster than real time a stand-in may run.
	MaxTimeScale = 10000
)

func dir(home string) string { return filepath.Join(home, ".togo-standin-ctl") }

func scalePath(home string) string { return filepath.Join(dir(home), "timescale") }

// TimeScale is how many times faster than real time the stand-in's pauses
// run: 1 in a real run, more in a test that must not wait. A missing or
// unreadable setting is 1.
func TimeScale(home string) float64 {
	b, err := os.ReadFile(scalePath(home))
	if err != nil {
		return 1
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
	if err != nil || math.IsNaN(v) || v < 1 || v > MaxTimeScale || strings.ContainsAny(string(b), "\r\n") {
		return 1
	}
	return v
}

// WriteTimeScale sets the scale for the stand-ins under home; 1 clears it.
func WriteTimeScale(home string, scale float64) error {
	if math.IsNaN(scale) || scale < 1 || scale > MaxTimeScale {
		return fmt.Errorf("ctl: a time scale is 1 to %d", MaxTimeScale)
	}
	if scale == 1 {
		if err := os.Remove(scalePath(home)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(dir(home), 0o700); err != nil {
		return err
	}
	return os.WriteFile(scalePath(home), []byte(strconv.FormatFloat(scale, 'f', -1, 64)), 0o600)
}

var sessionName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,63}$`)

func seedPath(home, session, ext string) string {
	return filepath.Join(dir(home), "seed-"+session+"."+ext)
}

// RequestSeed asks the stand-in of a session to write n finished earlier
// turns into its conversation, and waits until it has, or ctx ends.
func RequestSeed(ctx context.Context, home, session string, n int) error {
	if !sessionName.MatchString(session) {
		return errors.New("ctl: not a session id")
	}
	if n < 1 || n > MaxSeedTurns {
		return fmt.Errorf("ctl: turns is 1 to %d", MaxSeedTurns)
	}
	if err := os.MkdirAll(dir(home), 0o700); err != nil {
		return err
	}
	os.Remove(seedPath(home, session, "done"))
	body, _ := json.Marshal(map[string]int{"turns": n})
	tmp := seedPath(home, session, "tmp")
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, seedPath(home, session, "req")); err != nil {
		return err
	}
	for {
		if b, err := os.ReadFile(seedPath(home, session, "done")); err == nil {
			os.Remove(seedPath(home, session, "done"))
			var res struct {
				Error string `json:"error"`
			}
			json.Unmarshal(b, &res)
			if res.Error != "" {
				return errors.New(res.Error)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			os.Remove(seedPath(home, session, "req"))
			return errors.New("ctl: the agent did not write the turns in time")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// TakeSeed takes a pending seed request of a session, once.
func TakeSeed(home, session string) (turns int, ok bool) {
	if !sessionName.MatchString(session) {
		return 0, false
	}
	path := seedPath(home, session, "req")
	b, err := os.ReadFile(path)
	if err != nil || os.Remove(path) != nil {
		return 0, false
	}
	var req struct {
		Turns int `json:"turns"`
	}
	if json.Unmarshal(b, &req) != nil || req.Turns < 1 || req.Turns > MaxSeedTurns {
		FinishSeed(home, session, errors.New("not a seed request"))
		return 0, false
	}
	return req.Turns, true
}

// FinishSeed tells the requester the turns are written, or why not.
func FinishSeed(home, session string, err error) {
	res := map[string]string{}
	if err != nil {
		res["error"] = err.Error()
	}
	body, _ := json.Marshal(res)
	tmp := seedPath(home, session, "tmp2")
	if os.WriteFile(tmp, body, 0o600) == nil {
		os.Rename(tmp, seedPath(home, session, "done"))
	}
}
