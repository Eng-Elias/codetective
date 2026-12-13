package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Eng-Elias/codetective/internal/model"
)

func cfgWithProfile(t *testing.T, yaml string) *Config {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "codetective.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestProfileMatrix(t *testing.T) {
	cases := []struct {
		name       string
		profile    string
		wantFailOn string
		wantSkills string
		wantMinSev model.Severity
	}{
		{"chill", "chill", "high", "security,performance,correctness", model.SeverityHigh},
		{"balanced", "balanced", "high", "", ""}, // config default fail_on=high
		{"strict", "strict", "medium", "", ""},   // fix-now gate
		{"empty is balanced", "", "high", "", ""},
		{"unknown errors", "relaxed", "", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := cfgWithProfile(t, "version: 1\nprofile: "+tc.profile+"\n")
			spec, err := cfg.ResolveProfile()
			if tc.name == "unknown errors" {
				if err == nil {
					t.Fatal("expected error for unknown profile")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Thresholds.FailOn != tc.wantFailOn {
				t.Errorf("fail_on = %q, want %q", cfg.Thresholds.FailOn, tc.wantFailOn)
			}
			if cfg.ProfileSkills() != tc.wantSkills {
				t.Errorf("skills = %q, want %q", cfg.ProfileSkills(), tc.wantSkills)
			}
			if cfg.MinSeverity() != tc.wantMinSev {
				t.Errorf("min severity = %q, want %q", cfg.MinSeverity(), tc.wantMinSev)
			}
			_ = spec
		})
	}
}

func TestProfileExplicitFailOnWins(t *testing.T) {
	// yaml thresholds.fail_on beats the profile preset.
	cfg := cfgWithProfile(t, "version: 1\nprofile: chill\nthresholds:\n  fail_on: critical\n")
	if cfg.Thresholds.FailOn != "critical" {
		t.Fatalf("fail_on = %q, want critical (explicit yaml wins)", cfg.Thresholds.FailOn)
	}
}

func TestFilterMinSeverity(t *testing.T) {
	cfg := cfgWithProfile(t, "version: 1\nprofile: chill\n")
	findings := []model.Finding{
		{Severity: model.SeverityCritical, Path: "a.go"},
		{Severity: model.SeverityHigh, Path: "b.go"},
		{Severity: model.SeverityMedium, Path: "c.go"},
		{Severity: model.SeverityLow, Path: "d.go"},
	}
	got := cfg.FilterMinSeverity(findings)
	if len(got) != 2 {
		t.Fatalf("chill kept %d findings, want 2 (critical+high): %+v", len(got), got)
	}
	for _, f := range got {
		if model.SeverityRank(f.Severity) < model.SeverityRank(model.SeverityHigh) {
			t.Errorf("chill kept below-floor severity %s", f.Severity)
		}
	}
}

func TestPathInstructions(t *testing.T) {
	cfg := cfgWithProfile(t, `version: 1
path_instructions:
  - path: "docs/**"
    skip: true
  - path: "src/auth/**"
    instruction: "focus on auth bypass and session handling"
  - path: "gen/**"
    skip: true
    instruction: "ignored — skip wins"
`)
	if err := cfg.ValidateProfileAndInstructions(); err != nil {
		t.Fatal(err)
	}
	// skip globs
	skips := cfg.SkipGlobs()
	if len(skips) != 2 {
		t.Fatalf("SkipGlobs = %v, want 2", skips)
	}
	if !cfg.PathSkip("docs/guide.md") || !cfg.PathSkip("gen/out.go") {
		t.Error("PathSkip should match docs/ and gen/")
	}
	if cfg.PathSkip("src/auth/login.go") {
		t.Error("src/auth has instruction, not skip")
	}
	// instruction notes
	notes := cfg.PathNotes("src/auth/session.go")
	if len(notes) != 1 || notes[0] != "focus on auth bypass and session handling" {
		t.Fatalf("PathNotes = %v", notes)
	}
	if n := cfg.PathNotes("docs/x.md"); len(n) != 0 {
		t.Errorf("docs/ has skip only, got notes %v", n)
	}
	// FilterPaths drops skip-matched findings
	findings := []model.Finding{
		{Path: "docs/a.md", Severity: model.SeverityHigh},
		{Path: "src/auth/b.go", Severity: model.SeverityHigh},
		{Path: "src/main.go", Severity: model.SeverityHigh},
	}
	kept := cfg.FilterPaths(findings)
	found := map[string]bool{}
	for _, f := range kept {
		found[f.Path] = true
	}
	if found["docs/a.md"] {
		t.Error("docs/a.md should be filtered out by skip glob")
	}
	if !found["src/auth/b.go"] || !found["src/main.go"] {
		t.Errorf("non-skip paths dropped: %v", kept)
	}
}

func TestValidateProfileAndInstructions(t *testing.T) {
	bad := cfgWithProfile(t, `version: 1
path_instructions:
  - path: ""
    skip: true
`)
	if err := bad.ValidateProfileAndInstructions(); err == nil {
		t.Fatal("empty path should error")
	}
	bad2 := cfgWithProfile(t, `version: 1
path_instructions:
  - path: "x/**"
`)
	if err := bad2.ValidateProfileAndInstructions(); err == nil {
		t.Fatal("instruction without skip or text should error")
	}
}
