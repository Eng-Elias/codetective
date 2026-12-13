package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Eng-Elias/codetective/internal/model"
)

func TestLoadMissingFileDefaults(t *testing.T) {
	cfg, err := Load(t.TempDir())
	if err != nil {
		t.Fatalf("Load on empty dir: %v", err)
	}
	if cfg.Thresholds.FailOn != "high" {
		t.Errorf("default fail_on = %q, want high", cfg.Thresholds.FailOn)
	}
	if cfg.Scanners.TimeoutSec != 600 {
		t.Errorf("default timeout = %d, want 600", cfg.Scanners.TimeoutSec)
	}
	if len(cfg.DisabledSet()) != 0 {
		t.Error("expected no disabled scanners by default")
	}
}

func TestLoadFile(t *testing.T) {
	dir := t.TempDir()
	content := "scanners:\n  disabled: [zizmor]\n  timeout_sec: 30\nthresholds:\n  fail_on: medium\ndiff:\n  context_lines: 2\n"
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.DisabledSet()["zizmor"] {
		t.Error("zizmor should be disabled")
	}
	if cfg.Scanners.TimeoutSec != 30 {
		t.Errorf("timeout = %d, want 30", cfg.Scanners.TimeoutSec)
	}
	if cfg.Thresholds.FailOn != "medium" {
		t.Errorf("fail_on = %q, want medium", cfg.Thresholds.FailOn)
	}
	if cfg.Diff.ContextLines != 2 {
		t.Errorf("context_lines = %d, want 2", cfg.Diff.ContextLines)
	}
}

func TestPrecedenceFlagOverEnvOverFile(t *testing.T) {
	dir := t.TempDir()
	content := "thresholds:\n  fail_on: low\nreport:\n  format: json\n"
	os.WriteFile(filepath.Join(dir, FileName), []byte(content), 0o644)

	cfg, _ := Load(dir)
	// file value wins over defaults
	if cfg.Thresholds.FailOn != "low" {
		t.Errorf("file fail_on = %q, want low", cfg.Thresholds.FailOn)
	}

	// env beats file
	t.Setenv("CODETECTIVE_FAIL_ON", "medium")
	t.Setenv("CODETECTIVE_FORMAT", "sarif")
	cfg.ApplyEnv()
	if cfg.Thresholds.FailOn != "medium" {
		t.Errorf("env fail_on = %q, want medium", cfg.Thresholds.FailOn)
	}
	if cfg.Report.Format != "sarif" {
		t.Errorf("env format = %q, want sarif", cfg.Report.Format)
	}

	// flag beats env
	cfg.ApplyFlags("markdown", "critical")
	if cfg.Thresholds.FailOn != "critical" {
		t.Errorf("flag fail_on = %q, want critical", cfg.Thresholds.FailOn)
	}
	if cfg.Report.Format != "markdown" {
		t.Errorf("flag format = %q, want markdown", cfg.Report.Format)
	}

	// empty flag does not override
	cfg2, _ := Load(dir)
	cfg2.ApplyFlags("", "")
	if cfg2.Thresholds.FailOn != "low" {
		t.Errorf("empty flag must not override: fail_on = %q", cfg2.Thresholds.FailOn)
	}
}

func TestThresholdMatrix(t *testing.T) {
	high := model.Finding{Severity: model.SeverityHigh}
	med := model.Finding{Severity: model.SeverityMedium}
	crit := model.Finding{Severity: model.SeverityCritical}

	cases := []struct {
		failOn   string
		findings []model.Finding
		want     bool
	}{
		{"high", []model.Finding{high}, true},
		{"high", []model.Finding{med}, false},
		{"high", []model.Finding{crit}, true}, // critical >= high
		{"critical", []model.Finding{high}, false},
		{"critical", []model.Finding{crit}, true},
		{"medium", []model.Finding{med}, true},
		{"low", []model.Finding{med}, true},
		{"never", []model.Finding{crit}, false}, // never = reporting only
		{"high", nil, false},                    // no findings never fails
	}
	for _, c := range cases {
		cfg := Defaults()
		cfg.Thresholds.FailOn = c.failOn
		if got := cfg.ShouldFail(c.findings); got != c.want {
			t.Errorf("fail_on=%s findings=%v → %v, want %v", c.failOn, c.findings, got, c.want)
		}
		if err := cfg.ValidateFailOn(); err != nil {
			t.Errorf("fail_on=%s should validate: %v", c.failOn, err)
		}
	}
}

func TestValidateFailOnInvalid(t *testing.T) {
	cfg := Defaults()
	cfg.Thresholds.FailOn = "bogus"
	if err := cfg.ValidateFailOn(); err == nil {
		t.Error("invalid fail_on must error")
	}
}

func TestLoadLLMBlock(t *testing.T) {
	dir := t.TempDir()
	content := `llm:
  provider: anthropic-compatible
  base_url: https://proxy.example.com
  model: claude-sonnet-4-5
  api_key_env: MY_ANTHROPIC_KEY
  temperature: 0.2
  max_tokens: 8192
  timeout_sec: 60
  max_retries: 4
  max_calls: 50
  max_total_tokens: 200000
  agents:
    review:
      model: claude-haiku-4-5
    triage:
      model: claude-sonnet-4-5
`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	l := cfg.LLM
	if l.Provider != "anthropic-compatible" || l.BaseURL != "https://proxy.example.com" {
		t.Errorf("provider/base = %q %q", l.Provider, l.BaseURL)
	}
	if l.Model != "claude-sonnet-4-5" || l.APIKeyEnv != "MY_ANTHROPIC_KEY" {
		t.Errorf("model/keyenv = %q %q", l.Model, l.APIKeyEnv)
	}
	if l.Temperature == nil || *l.Temperature != 0.2 {
		t.Errorf("temperature = %v", l.Temperature)
	}
	if l.MaxTokens != 8192 || l.TimeoutSec != 60 || l.MaxRetries != 4 {
		t.Errorf("limits = %d/%d/%d", l.MaxTokens, l.TimeoutSec, l.MaxRetries)
	}
	if l.MaxCalls != 50 || l.MaxTotalTokens != 200000 {
		t.Errorf("budgets = %d/%d", l.MaxCalls, l.MaxTotalTokens)
	}
	if l.Agents.Review.Model != "claude-haiku-4-5" || l.Agents.Triage.Model != "claude-sonnet-4-5" {
		t.Errorf("agents = %+v", l.Agents)
	}
	if err := cfg.ValidateLLM(); err != nil {
		t.Errorf("ValidateLLM: %v", err)
	}
}

func TestLLMEnvOverrides(t *testing.T) {
	dir := t.TempDir()
	content := "llm:\n  provider: ollama\n  model: qwen3-coder:30b\n"
	os.WriteFile(filepath.Join(dir, FileName), []byte(content), 0o644)

	t.Setenv("CODETECTIVE_LLM_PROVIDER", "openai-compatible")
	t.Setenv("CODETECTIVE_LLM_BASE_URL", "https://gw.example.com/v1")
	t.Setenv("CODETECTIVE_LLM_MODEL", "gpt-5-mini")
	t.Setenv("CODETECTIVE_LLM_API_KEY_ENV", "GW_KEY")

	cfg, _ := Load(dir)
	cfg.ApplyEnv()
	l := cfg.LLM
	if l.Provider != "openai-compatible" || l.BaseURL != "https://gw.example.com/v1" {
		t.Errorf("env provider/base = %q %q", l.Provider, l.BaseURL)
	}
	if l.Model != "gpt-5-mini" || l.APIKeyEnv != "GW_KEY" {
		t.Errorf("env model/keyenv = %q %q", l.Model, l.APIKeyEnv)
	}
}

func TestLLMModelFor(t *testing.T) {
	l := LLM{Model: "shared", Agents: LLMAgents{
		Review: AgentLLM{Model: "review-m"},
	}}
	if got := l.ModelFor("review"); got != "review-m" {
		t.Errorf("review = %q", got)
	}
	if got := l.ModelFor("triage"); got != "shared" {
		t.Errorf("triage falls back = %q", got)
	}
}

func TestValidateLLM(t *testing.T) {
	// empty provider = disabled, always valid
	cfg := Defaults()
	if err := cfg.ValidateLLM(); err != nil {
		t.Errorf("default llm should validate: %v", err)
	}

	bad := Defaults()
	bad.LLM.Provider = "bogus"
	if err := bad.ValidateLLM(); err == nil {
		t.Error("invalid provider must error")
	}

	hot := Defaults()
	hot.LLM.Provider = "ollama"
	temp := 5.0
	hot.LLM.Temperature = &temp
	if err := hot.ValidateLLM(); err == nil {
		t.Error("temperature > 2 must error")
	}

	neg := Defaults()
	neg.LLM.Provider = "ollama"
	neg.LLM.MaxCalls = -1
	if err := neg.ValidateLLM(); err == nil {
		t.Error("negative max_calls must error")
	}

	// provider normalization: uppercase accepted
	up := Defaults()
	up.LLM.Provider = "OLLAMA"
	if err := up.ValidateLLM(); err != nil {
		t.Errorf("uppercase provider should normalize: %v", err)
	}
	if up.LLM.Provider != "ollama" {
		t.Errorf("provider not normalized: %q", up.LLM.Provider)
	}
}

func TestSecretWarnings(t *testing.T) {
	// clean config — no warnings
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, FileName), []byte("llm:\n  provider: ollama\n  api_key_env: OPENAI_API_KEY\n"), 0o644)
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", cfg.Warnings)
	}

	// raw api_key: must warn
	dir2 := t.TempDir()
	os.WriteFile(filepath.Join(dir2, FileName), []byte("llm:\n  provider: openai-compatible\n  api_key: sk-abcdefghijklmnopqrstuvwxyz\n"), 0o644)
	cfg2, _ := Load(dir2)
	if len(cfg2.Warnings) == 0 {
		t.Error("api_key: should produce a warning")
	}

	// token-shaped value anywhere must warn
	dir3 := t.TempDir()
	os.WriteFile(filepath.Join(dir3, FileName), []byte("# note: key ghp_abcdefghijklmnopqrstuvwxyz1234 here\n"), 0o644)
	cfg3, _ := Load(dir3)
	found := false
	for _, w := range cfg3.Warnings {
		if strings.Contains(w, "API key") {
			found = true
		}
	}
	if !found {
		t.Errorf("token-shaped value should warn, got %v", cfg3.Warnings)
	}
}

func TestFilterPaths(t *testing.T) {
	cfg := Defaults()
	cfg.Paths.Exclude = []string{"**/*_test.go", "vendor/**"}
	cfg.Paths.Include = nil

	findings := []model.Finding{
		{Path: "main.go"},
		{Path: "main_test.go"},
		{Path: "vendor/lib/x.go"},
		{Path: "internal/core.go"},
	}
	out := cfg.FilterPaths(findings)
	if len(out) != 2 {
		t.Fatalf("want 2 after exclude, got %d: %v", len(out), out)
	}

	cfg.Paths.Include = []string{"internal/**"}
	out = cfg.FilterPaths(findings)
	if len(out) != 1 || out[0].Path != "internal/core.go" {
		t.Errorf("include should keep only internal/core.go: %v", out)
	}
}
