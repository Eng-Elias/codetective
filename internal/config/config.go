// Package config loads codetective.yaml (v1 schema): scanners,
// thresholds, paths, report, diff. Precedence: flag > env > file > default.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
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
	Fix        Fix        `yaml:"fix"`
	// Profile selects a review preset (chill|balanced|strict) mapping to
	// skill selection, fail_on, and a severity floor. Explicit
	// thresholds/flags still win over the preset.
	Profile string `yaml:"profile"`
	// PathInstructions are per-glob directives: skip excludes matching
	// files from scanning/review; instruction feeds the AI-review prompt.
	PathInstructions []PathInstruction `yaml:"path_instructions"`
	// Warnings collects non-fatal config issues (e.g. key-shaped values
	// found in the file). Populated by Load; printed by callers.
	Warnings []string `yaml:"-"`
}

// LLM configures the AI layer (v0.4+). Provider "" disables the AI
// layer entirely — the deterministic pipeline is unaffected.
type LLM struct {
	Provider  string `yaml:"provider"`    // openai-compatible | anthropic-compatible | ollama | ""
	BaseURL   string `yaml:"base_url"`    // custom endpoint for *-compatible providers
	Model     string `yaml:"model"`       // e.g. gpt-5-mini, claude-sonnet-4-5, qwen3-coder
	APIKeyEnv string `yaml:"api_key_env"` // env var holding the key — never the key itself

	Temperature *float64 `yaml:"temperature"` // nil = provider default; 0 = deterministic
	MaxTokens   int      `yaml:"max_tokens"`  // per-call output cap; 0 = provider default
	TimeoutSec  int      `yaml:"timeout_sec"` // per-request timeout
	MaxRetries  int      `yaml:"max_retries"` // retries on 429/5xx/transport errors

	// SessionID is sent as the x-opencode-session header — required by
	// OpenCode Go/Console gateways for routing + prompt-cache affinity.
	// "auto" generates a stable per-run ID; a literal value is sent as-is.
	SessionID string `yaml:"session_id"`

	// Cost guardrails — per-scan budgets, 0 = unlimited.
	MaxCalls       int `yaml:"max_calls"`        // total LLM calls per scan (--max-llm-calls overrides)
	MaxTotalTokens int `yaml:"max_total_tokens"` // total tokens (prompt+completion) per scan

	Agents LLMAgents `yaml:"agents"` // per-agent overrides

	// Provenance: true when the value came from codetective.yaml rather
	// than env/flags. A PR can rewrite the yaml, so CI guardrails
	// distrust repo-supplied endpoint/key-env (they decide where code
	// and credentials are sent). Populated by Load/ApplyEnv.
	BaseURLFromFile   bool `yaml:"-"`
	APIKeyEnvFromFile bool `yaml:"-"`
}

// LLMAgents holds per-agent settings under llm.agents.*.
type LLMAgents struct {
	Review AgentLLM `yaml:"review"`
	Triage AgentLLM `yaml:"triage"`
	Fix    AgentLLM `yaml:"fix"`
}

// AgentLLM is the per-agent override block.
type AgentLLM struct {
	Model string `yaml:"model"` // overrides llm.model for this agent only
}

// ModelFor returns the effective model for an agent ("review", "triage"):
// the per-agent override wins over the shared llm.model.
func (l LLM) ModelFor(agent string) string {
	var override string
	switch agent {
	case "review":
		override = l.Agents.Review.Model
	case "triage":
		override = l.Agents.Triage.Model
	case "fix":
		override = l.Agents.Fix.Model
	}
	if override != "" {
		return override
	}
	return l.Model
}

// Enabled reports whether the AI layer is configured.
func (l LLM) Enabled() bool {
	return l.Provider != ""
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

// PathInstruction is one per-glob directive. Skip drops matching files
// from scan scope and post-scan filtering; Instruction is free text
// appended to the AI-review prompt for matching files.
type PathInstruction struct {
	Path        string `yaml:"path"`
	Skip        bool   `yaml:"skip"`
	Instruction string `yaml:"instruction"`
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

// Fix configures 'codetective fix' behavior.
type Fix struct {
	// TestCmd is an optional repo test command (e.g. "go test ./...")
	// run after patches are applied; a non-zero exit warns that the
	// fixes may have broken the build. Empty = skip verification.
	TestCmd string `yaml:"test_cmd"`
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
		// LLM defaults apply only when provider is enabled; Provider ""
		// keeps the AI layer off.
		LLM: LLM{TimeoutSec: 120, MaxRetries: 2},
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
	// Profile preset supplies fail_on only when the yaml did not set
	// thresholds.fail_on explicitly — env/flag overrides still apply
	// later via ApplyEnv/ApplyFlags.
	if spec, err := cfg.ResolveProfile(); err == nil && spec.FailOn != "" && !yamlHasKey(data, "thresholds", "fail_on") {
		cfg.Thresholds.FailOn = spec.FailOn
	}
	cfg.LLM.BaseURLFromFile = cfg.LLM.BaseURL != ""
	cfg.LLM.APIKeyEnvFromFile = cfg.LLM.APIKeyEnv != ""
	cfg.Warnings = secretWarnings(data)
	if len(cfg.Scanners.Args) > 0 {
		cfg.Warnings = append(cfg.Warnings,
			"scanners.args forwards extra arguments to scanner binaries — review before running on untrusted pull requests")
	}
	return cfg, nil
}

// yamlHasKey reports whether a nested yaml key path exists in raw
// config bytes (e.g. "thresholds", "fail_on").
func yamlHasKey(data []byte, path ...string) bool {
	var raw any
	if yaml.Unmarshal(data, &raw) != nil {
		return false
	}
	cur := raw
	for _, k := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return false
		}
		cur, ok = m[k]
		if !ok {
			return false
		}
	}
	return true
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
	// LLM overrides — CODETECTIVE_LLM_* mirrors the yaml keys.
	if v := os.Getenv("CODETECTIVE_LLM_PROVIDER"); v != "" {
		c.LLM.Provider = v
	}
	if v := os.Getenv("CODETECTIVE_LLM_BASE_URL"); v != "" {
		c.LLM.BaseURL = v
		c.LLM.BaseURLFromFile = false // env is operator-controlled, not repo-supplied
	}
	if v := os.Getenv("CODETECTIVE_LLM_MODEL"); v != "" {
		c.LLM.Model = v
	}
	if v := os.Getenv("CODETECTIVE_LLM_API_KEY_ENV"); v != "" {
		c.LLM.APIKeyEnv = v
		c.LLM.APIKeyEnvFromFile = false
	}
	if v := os.Getenv("CODETECTIVE_LLM_SESSION_ID"); v != "" {
		c.LLM.SessionID = v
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

// ValidateLLM normalizes and checks the llm block. Provider "" means the
// AI layer is disabled and is always valid.
func (c *Config) ValidateLLM() error {
	l := &c.LLM
	l.Provider = strings.ToLower(strings.TrimSpace(l.Provider))
	switch l.Provider {
	case "", "openai-compatible", "anthropic-compatible", "ollama":
	default:
		return fmt.Errorf("llm.provider %q invalid — use openai-compatible|anthropic-compatible|ollama", l.Provider)
	}
	if l.Temperature != nil && (*l.Temperature < 0 || *l.Temperature > 2) {
		return fmt.Errorf("llm.temperature %v out of range — use 0..2", *l.Temperature)
	}
	for name, n := range map[string]int{
		"llm.max_tokens":       l.MaxTokens,
		"llm.timeout_sec":      l.TimeoutSec,
		"llm.max_retries":      l.MaxRetries,
		"llm.max_calls":        l.MaxCalls,
		"llm.max_total_tokens": l.MaxTotalTokens,
	} {
		if n < 0 {
			return fmt.Errorf("%s must be >= 0", name)
		}
	}
	return nil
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

// secretKeyPattern matches yaml mapping keys that would hold a raw secret.
// api_key_env is the supported pattern (names an env var) and is not listed.
var secretKeyPattern = regexp.MustCompile(`(?m)^\s*(?:api[_-]?key|apikey|secret[_-]?key|access[_-]?token|auth[_-]?token|password|passwd|secret)\s*:`)

// secretValuePatterns match well-known token shapes. Kept to established
// prefixes to limit false positives; the api_key warning above is the
// primary guard since our schema has no secret-bearing keys at all.
var secretValuePatterns = []*regexp.Regexp{
	regexp.MustCompile(`\bsk-(?:ant-|proj-|or-|svcacct-)?[A-Za-z0-9_-]{16,}\b`),
	regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
	regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`),
}

// secretWarnings scans raw config bytes for key-shaped values. Secrets are
// only ever read from env vars (llm.api_key_env names the var); a raw key
// in codetective.yaml is both unsupported and a leak risk, so we warn.
func secretWarnings(data []byte) []string {
	var warnings []string
	seen := map[string]bool{}
	add := func(msg string) {
		if !seen[msg] {
			seen[msg] = true
			warnings = append(warnings, msg)
		}
	}
	if secretKeyPattern.Match(data) {
		add("config contains a secret-looking key (api_key/secret/token/password) — codetective never reads keys from this file; use llm.api_key_env to name an environment variable instead")
	}
	for _, re := range secretValuePatterns {
		if re.Match(data) {
			add("config contains what looks like an API key/token — remove it; keys belong in env vars referenced by llm.api_key_env")
			break
		}
	}
	return warnings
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

# llm: (v0.4 AI layer — optional; omit or provider: "" to disable)
# Secrets hygiene: api_key_env names an ENV VAR holding the key —
# never put the key itself in this file.
#llm:
#  provider: ollama              # ollama | openai-compatible | anthropic-compatible
#  base_url: http://localhost:11434/v1   # default per provider; /v1-style root for *-compatible
#  model: qwen3-coder:30b
#  api_key_env: OPENAI_API_KEY   # env var name, not the key (ollama needs none)
#  temperature: 0                # 0 = deterministic (recommended for review)
#  max_tokens: 4096              # per-call output cap (0 = provider default)
#  timeout_sec: 120
#  max_retries: 2                # retries on 429/5xx only
#  max_calls: 0                  # per-scan LLM call cap (0 = unlimited)
#  max_total_tokens: 0           # per-scan token budget (0 = unlimited)
#  session_id: ""                # x-opencode-session header (required by OpenCode Go/Console);
#                                # "auto" = stable per-run ID, literal = sent as-is
#  agents:                       # per-agent model overrides
#    review:
#      model: ""
#    triage:
#      model: ""
#    fix:
#      model: ""

# fix: (v0.4 — 'codetective fix' local patch application)
#fix:
#  # repo test command run after applying patches; non-zero exit warns
#  test_cmd: "go test ./..."
`
