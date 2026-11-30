package config

import (
	"os"
	"path/filepath"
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
		{"high", []model.Finding{crit}, true},   // critical >= high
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
