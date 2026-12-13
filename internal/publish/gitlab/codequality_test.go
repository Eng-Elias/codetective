package gitlab

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Eng-Elias/codetective/internal/model"
)

func TestWriteCodeQualityReport(t *testing.T) {
	findings := []model.Finding{
		{
			Path: "./app.py", Line: 12, Severity: model.SeverityCritical,
			Message: "sql injection", Fingerprint: "fpv1:aaa",
			RuleIDs: []string{"codetective.sqli"}, Category: model.CategorySecurity,
		},
		{
			Path: "lib.go", Line: 0, Severity: model.SeverityLow,
			Message: "unused var", Fingerprint: "fpv1:bbb",
			Scanners: []string{"opengrep"},
		},
	}
	path := filepath.Join(t.TempDir(), "gl-code-quality-report.json")
	if err := WriteCodeQualityReport(findings, path, "v0.5.0"); err != nil {
		t.Fatalf("WriteCodeQualityReport: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read report: %v", err)
	}
	var issues []map[string]any
	if err := json.Unmarshal(data, &issues); err != nil {
		t.Fatalf("report is not a JSON array: %v", err)
	}
	if len(issues) != 2 {
		t.Fatalf("got %d issues, want 2", len(issues))
	}

	first := issues[0]
	if first["fingerprint"] != "fpv1:aaa" {
		t.Errorf("fingerprint = %v", first["fingerprint"])
	}
	if first["severity"] != "blocker" {
		t.Errorf("critical should map to blocker, got %v", first["severity"])
	}
	if first["engine_name"] != "codetective" || first["engine_version"] != "v0.5.0" {
		t.Errorf("engine fields = %v %v", first["engine_name"], first["engine_version"])
	}
	loc := first["location"].(map[string]any)
	if loc["path"] != "app.py" {
		t.Errorf("location.path = %v, want app.py (./ stripped)", loc["path"])
	}
	lines := loc["lines"].(map[string]any)
	if lines["begin"] != float64(12) {
		t.Errorf("location.lines.begin = %v", lines["begin"])
	}

	second := issues[1]
	if second["severity"] != "minor" {
		t.Errorf("low should map to minor, got %v", second["severity"])
	}
	lines2 := second["location"].(map[string]any)["lines"].(map[string]any)
	if lines2["begin"] != float64(1) {
		t.Errorf("line 0 should clamp to 1, got %v", lines2["begin"])
	}
}

func TestWriteCodeQualityReportEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gl-code-quality-report.json")
	if err := WriteCodeQualityReport(nil, path, "dev"); err != nil {
		t.Fatalf("WriteCodeQualityReport: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "[]\n" {
		t.Errorf("empty report should be `[]`, got %q", string(data))
	}
}

func TestGitLabSeverityMapping(t *testing.T) {
	cases := map[model.Severity]string{
		model.SeverityCritical: "blocker",
		model.SeverityHigh:     "critical",
		model.SeverityMedium:   "major",
		model.SeverityLow:      "minor",
		model.SeverityInfo:     "info",
		model.Severity(""):     "major",
	}
	for in, want := range cases {
		if got := gitlabSeverity(in); got != want {
			t.Errorf("gitlabSeverity(%q) = %q, want %q", in, got, want)
		}
	}
}
