package sarif

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/Eng-Elias/codetective/internal/model"
)

// TestGoldenNormalized: full pipeline on the opengrep fixture —
// parse → dedupe → JSON must match the golden file exactly.
// Regenerate with: go test ./internal/sarif/ -run TestGolden -update
var update = os.Getenv("UPDATE_GOLDEN") == "1"

func TestGoldenNormalized(t *testing.T) {
	fs, err := ParseFile("testdata/opengrep_fixture.sarif", "opengrep", "/repo")
	if err != nil {
		t.Fatal(err)
	}
	merged := model.Dedupe(fs)
	got, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	goldenPath := "testdata/golden_normalized.json"
	if update {
		if err := os.WriteFile(goldenPath, got, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Log("golden updated")
	}
	want, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden (run with UPDATE_GOLDEN=1 to create): %v", err)
	}
	if string(want) != string(got) {
		t.Errorf("normalized output drifted from golden.\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

// TestGoldenSecretsNormalized: trivy secret + misconfig pipeline.
func TestGoldenSecretsNormalized(t *testing.T) {
	var all []model.Finding
	for _, f := range []string{"testdata/trivy_secret.sarif", "testdata/trivy_misconfig.sarif"} {
		fs, err := ParseFile(f, "trivy", "/repo")
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, fs...)
	}
	merged := model.Dedupe(all)
	got, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	goldenPath := "testdata/golden_trivy_normalized.json"
	if update {
		if err := os.WriteFile(goldenPath, got, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Log("golden updated")
	}
	want, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if string(want) != string(got) {
		t.Errorf("trivy normalized output drifted.\n--- got ---\n%s", got)
	}
}
