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

// Turn is one earlier turn in the caller's own words: a prompt, at most
// one tool step, a reply and how it ended.
type Turn struct {
	Prompt string `json:"prompt"`
	Reply  string `json:"reply"`
	Tool   *Tool  `json:"tool,omitempty"`
	// End is how the turn ended: "" or "finished", "failed" (the agent
	// reported an error) or "stopped" (the user interrupted it). The
	// reply is on record in each case.
	End string `json:"end,omitempty"`
}

// Tool is the tool step of a Turn. Kind is "read", "shell" or "edit".
type Tool struct {
	Kind    string `json:"kind"`
	Path    string `json:"path,omitempty"`
	Command string `json:"command,omitempty"`
	Old     string `json:"old,omitempty"`
	New     string `json:"new,omitempty"`
	Output  string `json:"output,omitempty"`
}

// Seed is what a seed request asks for: Turns turns of the stand-in's own
// stock, or the turns of Story when there are any.
type Seed struct {
	Turns int    `json:"turns"`
	Story []Turn `json:"story,omitempty"`
}

func (s Seed) valid() bool {
	if s.Turns < 1 || s.Turns > MaxSeedTurns || len(s.Story) != 0 && len(s.Story) != s.Turns {
		return false
	}
	for _, t := range s.Story {
		if t.Prompt == "" || t.Reply == "" ||
			t.Tool != nil && t.Tool.Kind != "read" && t.Tool.Kind != "shell" && t.Tool.Kind != "edit" ||
			t.End != "" && t.End != "finished" && t.End != "failed" && t.End != "stopped" {
			return false
		}
	}
	return true
}

// RequestSeed asks the stand-in of a session to write n finished earlier
// turns into its conversation, and waits until it has, or ctx ends.
func RequestSeed(ctx context.Context, home, session string, n int) error {
	return request(ctx, home, session, Seed{Turns: n})
}

// RequestSeedTurns is RequestSeed with the turns to write.
func RequestSeedTurns(ctx context.Context, home, session string, story []Turn) error {
	return request(ctx, home, session, Seed{Turns: len(story), Story: story})
}

func request(ctx context.Context, home, session string, seed Seed) error {
	if !sessionName.MatchString(session) {
		return errors.New("ctl: not a session id")
	}
	if !seed.valid() {
		return fmt.Errorf("ctl: a seed is 1 to %d turns, each with a prompt and a reply", MaxSeedTurns)
	}
	if err := os.MkdirAll(dir(home), 0o700); err != nil {
		return err
	}
	os.Remove(seedPath(home, session, "done"))
	body, err := json.Marshal(seed)
	if err != nil {
		return err
	}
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
func TakeSeed(home, session string) (seed Seed, ok bool) {
	if !sessionName.MatchString(session) {
		return Seed{}, false
	}
	path := seedPath(home, session, "req")
	b, err := os.ReadFile(path)
	if err != nil || os.Remove(path) != nil {
		return Seed{}, false
	}
	if json.Unmarshal(b, &seed) != nil || !seed.valid() {
		FinishSeed(home, session, errors.New("not a seed request"))
		return Seed{}, false
	}
	return seed, true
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
