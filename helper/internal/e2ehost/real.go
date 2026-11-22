package e2ehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// KeyVar is the one variable a real-agent run takes from the host's own
// environment and hands to the staged agent. Its value is never printed,
// logged or written to a file.
const KeyVar = "OPENROUTER_API_KEY"

// DefaultRealModel is the model a real OpenCode run uses unless told otherwise.
const DefaultRealModel = "openrouter/anthropic/claude-haiku-4.5"

// RealModels are the models a real-agent run may use: low-cost ones on
// OpenRouter. A run spends real money, so nothing else is taken, and a local
// or self-hosted model can never be selected.
var RealModels = []string{DefaultRealModel, "openrouter/deepseek/deepseek-v4-flash"}

// RealAgent is the real agent a host stages in place of a stand-in.
type RealAgent struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Model   string `json:"model"`
}

var versionRE = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// parseMajor returns the major version in the first x.y.z of out.
func parseMajor(out string) (major int, version string, ok bool) {
	m := versionRE.FindStringSubmatch(out)
	if m == nil {
		return 0, "", false
	}
	n, _ := strconv.Atoi(m[1])
	return n, m[0], true
}

// opencodeConfig is the sandbox's OpenCode config: the model, the title model
// and no self-update (OpenCode 2 reads "autoupdate" as update: disable) and
// no sharing. It holds no credential.
func opencodeConfig(model string) ([]byte, error) {
	return json.MarshalIndent(map[string]any{
		"$schema":     "https://opencode.ai/config.json",
		"model":       model,
		"small_model": model,
		"autoupdate":  false,
		"share":       "disabled",
	}, "", "  ")
}

// prepareReal checks the request for a real agent and, when it holds, links
// the binary into the sandbox's bin folder, writes its config under the
// sandbox's XDG folders and sets what the staged environment needs. It runs
// after the folders exist.
func (h *Host) prepareReal(opt Options) error {
	if opt.RealAgent == "" {
		return nil
	}
	if opt.RealAgent != "opencode" {
		return fmt.Errorf("e2ehost: --real-agent %q is not supported; only opencode is", opt.RealAgent)
	}
	key := os.Getenv(KeyVar)
	if key == "" {
		return fmt.Errorf("e2ehost: --real-agent needs %s in the environment of this process", KeyVar)
	}
	model := opt.RealModel
	if model == "" {
		model = DefaultRealModel
	}
	if !slices.Contains(RealModels, model) {
		return fmt.Errorf("e2ehost: --real-model %q is not allowed; use one of %s", model, strings.Join(RealModels, ", "))
	}
	path, err := exec.LookPath(opt.RealAgent)
	if err != nil {
		return fmt.Errorf("e2ehost: --real-agent opencode: no opencode on PATH")
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	st := h.stage
	st.RealAgent = opt.RealAgent
	st.AgentEnv = []string{KeyVar + "=" + key}
	v, err := realVersion(real, st)
	if err != nil {
		return err
	}
	if err := os.Symlink(real, filepath.Join(st.BinDir, opt.RealAgent)); err != nil {
		return err
	}
	cfg, err := opencodeConfig(model)
	if err != nil {
		return err
	}
	dir := filepath.Join(st.XDGConfig(), "opencode")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, d := range []string{st.XDGData(), st.XDGCache(), st.XDGState()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "opencode.json"), append(cfg, '\n'), 0o600); err != nil {
		return err
	}
	h.real = &RealAgent{Name: opt.RealAgent, Version: v, Model: model}
	h.logf("real agent %s %s, model %s", h.real.Name, h.real.Version, model)
	return nil
}

// realVersion runs the binary's --version in the staged environment and
// refuses anything but major version 2.
func realVersion(bin string, st *Stage) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--version")
	cmd.Env = st.Env()
	cmd.Dir = st.WorkDir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("e2ehost: opencode --version failed: %w", err)
	}
	major, v, ok := parseMajor(string(out))
	if !ok {
		return "", errors.New("e2ehost: cannot read the version from opencode --version")
	}
	if major != 2 {
		return "", fmt.Errorf("e2ehost: opencode %s is not a 2.x release; --real-agent needs OpenCode 2", v)
	}
	return v, nil
}
