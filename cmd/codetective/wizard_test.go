package main

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/Eng-Elias/codetective/internal/config"
)

func TestWizardDefaults(t *testing.T) {
	// all-empty input = every default accepted
	in := strings.NewReader("\n\n\n\n\n")
	var out strings.Builder
	a := runWizard(in, &out)

	if !a.scanners["opengrep"] || !a.scanners["trivy"] || !a.scanners["zizmor"] {
		t.Error("default should enable all scanners")
	}
	if a.failOn != "high" {
		t.Errorf("default failOn = %q, want high", a.failOn)
	}
	if a.provider != "" {
		t.Errorf("default provider = %q, want empty (none)", a.provider)
	}
}

func TestWizardCustomAnswers(t *testing.T) {
	// n (no opengrep), y, y, threshold 1 (critical), provider 3 (openai-compat), then texts
	in := strings.NewReader("n\ny\ny\n1\n3\nhttps://example.com/v1\nmy-model\nMY_KEY\n")
	var out strings.Builder
	a := runWizard(in, &out)

	if a.scanners["opengrep"] {
		t.Error("opengrep should be disabled by 'n'")
	}
	if a.failOn != "critical" {
		t.Errorf("failOn = %q, want critical", a.failOn)
	}
	if a.provider != "openai-compatible" {
		t.Errorf("provider = %q, want openai-compatible", a.provider)
	}
	if a.baseURL != "https://example.com/v1" || a.model != "my-model" || a.apiKeyEnv != "MY_KEY" {
		t.Errorf("llm fields wrong: %+v", a)
	}
}

func TestRenderConfigParses(t *testing.T) {
	a := wizardAnswers{
		scanners:  map[string]bool{"opengrep": true, "trivy": false, "zizmor": true},
		failOn:    "medium",
		provider:  "ollama",
		model:     "qwen3-coder:30b",
	}
	out := renderConfig(a)

	var cfg config.Config
	if err := yaml.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("rendered config must parse as valid yaml schema: %v\n%s", err, out)
	}
	if cfg.Thresholds.FailOn != "medium" {
		t.Errorf("fail_on = %q", cfg.Thresholds.FailOn)
	}
	if !cfg.DisabledSet()["trivy"] {
		t.Error("trivy should be in disabled list")
	}
	if cfg.LLM.Provider != "ollama" || cfg.LLM.Model != "qwen3-coder:30b" {
		t.Errorf("llm block wrong: %+v", cfg.LLM)
	}
}
