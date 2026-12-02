// Package config loads codetective.yaml (v1 schema): scanners,
// thresholds, paths, report, diff. Precedence: flag > env > file > default.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Eng-Elias/codetective/internal/model"
)

// Config is the codetective.yaml schema (v1).
type Config struct {
	Version    int        `yaml:"version"`
	Scanners   Scanners   `yaml:"scanners"`
	Thresholds Thresholds `yaml:"thresholds"`
	Paths      Paths      `yaml:"paths"`
	Report     Report     `yaml:"report"`
	Diff       Diff       `yaml:"diff"`
	Publish    Publish    `yaml:"publish"`
	LLM        LLM        `yaml:"llm"`
}

// LLM configures the AI layer (v0.4+) — written by 'codetective init',
// unused by the deterministic v0.2 scan path.
type LLM struct {
	Provider  string `yaml:"provider"`    // openai-compatible | anthropic-compatible | ollama | ""
	BaseURL   string `yaml:"base_url"`    // custom endpoint for *-compatible providers
	Model     string `yaml:"model"`       // e.g. gpt-5-mini, claude-sonnet-4-5, qwen3-coder
	APIKeyEnv string `yaml:"api_key_env"` // env var holding the key — never the key itself
}

type Scanners struct {
	Disabled   []string          `yaml:"disabled"`
	TimeoutSec int               `yaml:"timeout_sec"`
	Args       map[string]string `yaml:"args"` // per-scanner extra args
}

type Thresholds struct {
	// FailOn: findings at or above this severity exit 1.
	// One of critical|high|medium|low|info|never.
	FailOn string `yaml:"fail_on"`
}

type Paths struct {
	Include []string `yaml:"include"` // if non-empty, only matching files report
	Exclude []string `yaml:"exclude"` // matching files are dropped
}

type Report struct {
	Format string `yaml:"format"` // markdown|json|sarif
	Output string `yaml:"output"` // file path, "" = stdout
}

type Diff struct {
	// ContextLines widens scope around hunks — the line-drift escape hatch.
	ContextLines int `yaml:"context_lines"`
}

// Publish controls optional GitHub publishing surfaces. The sticky
// comment remains the baseline; annotations and SARIF upload are additive.
type Publish struct {
	Annotations bool   `yaml:"annotations"`  // batch inline review comments on diff lines
	SARIFUpload string `yaml:"sarif_upload"` // auto|never|always
}

const FileName = "codetective.yaml"

// Defaults returns the built-in config (lowest precedence).
func Defaults() *Config {
	return &Config{
		Version:    1,
		Scanners:   Scanners{TimeoutSec: 600},
		Thresholds: Thresholds{FailOn: "high"},
		Report:     Report{Format: "markdown"},
		Publish:    Publish{Annotations: true, SARIFUpload: "auto"},
	}
}

// Load reads codetective.yaml from repoRoot over the defaults.
// Missing file is not an error — defaults apply.
func Load(repoRoot string) (*Config, error) {
	cfg := Defaults()
	data, err := os.ReadFile(filepath.Join(repoRoot, FileName))
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", FileName, err)
	}
	return cfg, nil
}

// ApplyEnv applies CODETECTIVE_* environment overrides.
func (c *Config) ApplyEnv() {
	if v := os.Getenv("CODETECTIVE_FAIL_ON"); v != "" {
		c.Thresholds.FailOn = v
	}
	if v := os.Getenv("CODETECTIVE_FORMAT"); v != "" {
		c.Report.Format = v
	}
	if v := os.Getenv("CODETECTIVE_SCANNERS_TIMEOUT"); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			c.Scanners.TimeoutSec = n
		}
	}
}

// ApplyFlags applies explicit flag overrides. Empty values are ignored
// (flags default empty so file/env still count when flag absent).
func (c *Config) ApplyFlags(format, failOn string) {
	if format != "" {
		c.Report.Format = format
	}
	if failOn != "" {
		c.Thresholds.FailOn = failOn
	}
}

// ValidateFailOn normalizes and checks the fail_on value.
func (c *Config) ValidateFailOn() error {
	switch strings.ToLower(c.Thresholds.FailOn) {
	case "critical", "high", "medium", "low", "info", "never":
		return nil
	}
	return fmt.Errorf("thresholds.fail_on %q invalid — use critical|high|medium|low|info|never", c.Thresholds.FailOn)
}

// ValidatePublish normalizes publish settings.
func (c *Config) ValidatePublish() error {
	switch strings.ToLower(c.Publish.SARIFUpload) {
	case "auto", "never", "always":
		c.Publish.SARIFUpload = strings.ToLower(c.Publish.SARIFUpload)
		return nil
	case "":
		c.Publish.SARIFUpload = "auto"
		return nil
	}
	return fmt.Errorf("publish.sarif_upload %q invalid — use auto|never|always", c.Publish.SARIFUpload)
}

// ShouldFail reports whether findings cross the fail_on threshold.
func (c *Config) ShouldFail(findings []model.Finding) bool {
	if strings.EqualFold(c.Thresholds.FailOn, "never") {
		return false
	}
	threshold := rankOf(c.Thresholds.FailOn)
	for _, f := range findings {
		if model.SeverityRank(f.Severity) >= threshold {
			return true
		}
	}
	return false
}

func rankOf(s string) int {
	switch strings.ToLower(s) {
	case "critical":
		return model.SeverityRank(model.SeverityCritical)
	case "high":
		return model.SeverityRank(model.SeverityHigh)
	case "medium":
		return model.SeverityRank(model.SeverityMedium)
	case "low":
		return model.SeverityRank(model.SeverityLow)
	case "info":
		return model.SeverityRank(model.SeverityInfo)
	}
	return model.SeverityRank(model.SeverityHigh)
}

// DisabledSet returns the disabled scanner names as a set.
func (c *Config) DisabledSet() map[string]bool {
	out := make(map[string]bool, len(c.Scanners.Disabled))
	for _, n := range c.Scanners.Disabled {
		out[n] = true
	}
	return out
}

const Starter = `# codetective.yaml — engine configuration (v1)
# Full reference: rebuild_docs/ (planning) — generated by 'codetective init'
version: 1

scanners:
  # scanner names to skip: opengrep, trivy, zizmor
  disabled: []
  # per-scanner timeout in seconds (0 = default 600)
  timeout_sec: 600
  # per-scanner extra CLI args, e.g.:
  # args:
  #   opengrep: "--strict"

thresholds:
  # exit code 1 when findings at or above this severity exist:
  # critical | high | medium | low | info | never
  fail_on: high

paths:
  # if non-empty, only matching files are reported (doublestar globs)
  include: []
  # matching files are dropped from results
  exclude: []
  # exclude:
  #   - "**/*_test.go"
  #   - "vendor/**"

report:
  # markdown | json | sarif
  format: markdown
  # output file — empty means stdout
  output: ""

diff:
  # widen diff scoping by N lines around each hunk (line-drift tolerance)
  context_lines: 0

publish:
  # post one batched review with inline comments for findings on diff lines
  annotations: true
  # upload normalized SARIF to GitHub code scanning: auto | never | always
  sarif_upload: auto
`
