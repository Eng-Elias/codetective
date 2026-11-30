// Package config loads codetective.yaml (v1 schema): scanners,
// thresholds, paths, report, llm. Precedence: flag > env > file > default.
package config

import (
	"errors"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// Config is the codetective.yaml schema (v1, grows per round).
type Config struct {
	Scanners Scanners `yaml:"scanners"`
}

type Scanners struct {
	// Disabled lists scanner names to skip (e.g. [zizmor]).
	Disabled []string `yaml:"disabled"`
	// TimeoutSec per scanner, 0 = default.
	TimeoutSec int `yaml:"timeout_sec"`
}

const FileName = "codetective.yaml"

// Load reads codetective.yaml from repoRoot. Missing file is not an
// error — defaults apply.
func Load(repoRoot string) (*Config, error) {
	cfg := &Config{}
	data, err := os.ReadFile(filepath.Join(repoRoot, FileName))
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// DisabledSet returns the disabled scanner names as a set.
func (c *Config) DisabledSet() map[string]bool {
	out := make(map[string]bool, len(c.Scanners.Disabled))
	for _, n := range c.Scanners.Disabled {
		out[n] = true
	}
	return out
}
