// Check the runner images and registry orbs in the CircleCI configuration.
package main

import (
	"fmt"
	"os"
	"regexp"

	"gopkg.in/yaml.v3"
)

type runner struct {
	Docker  []struct{ Image string }
	MacOS   *struct{ Xcode string } `yaml:"macos"`
	Machine *struct{ Image string }
}

type config struct {
	Executors map[string]runner
	Jobs      map[string]runner
	Orbs      map[string]yaml.Node
}

var (
	exactVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	imagePin     = regexp.MustCompile(`(@sha256:[0-9a-f]{64}|:[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9._-]+)?)$`)
	orbPin       = regexp.MustCompile(`@[0-9]+\.[0-9]+\.[0-9]+$`)
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: check-circleci-pinned config.yml")
		os.Exit(2)
	}
	if err := check(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func check(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var cfg config
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return err
	}
	for name, orb := range cfg.Orbs {
		if orb.Kind == yaml.AliasNode && orb.Alias != nil {
			orb = *orb.Alias
		}
		if orb.Kind == yaml.MappingNode {
			continue // An inline orb is versioned with the configuration.
		}
		if !orbPin.MatchString(orb.Value) {
			return fmt.Errorf("orb %s needs an exact version: %q", name, orb.Value)
		}
	}
	for _, runners := range []map[string]runner{cfg.Executors, cfg.Jobs} {
		for name, r := range runners {
			for _, image := range r.Docker {
				if !imagePin.MatchString(image.Image) {
					return fmt.Errorf("runner %s needs a Docker image pin: %q", name, image.Image)
				}
			}
			if r.Machine != nil && !imagePin.MatchString(r.Machine.Image) {
				return fmt.Errorf("runner %s needs a machine image pin: %q", name, r.Machine.Image)
			}
			if r.MacOS != nil && !exactVersion.MatchString(r.MacOS.Xcode) {
				return fmt.Errorf("runner %s needs an exact Xcode version: %q", name, r.MacOS.Xcode)
			}
		}
	}
	return nil
}
