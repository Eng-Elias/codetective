package runners

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakeRunner simulates a scanner: sleeps, then writes a minimal SARIF file.
type fakeRunner struct {
	name     string
	delay    time.Duration
	detect   bool
	failErr  error // non-nil -> Run returns this error
	findings int
}

func (f *fakeRunner) Name() string                 { return f.name }
func (f *fakeRunner) Version() string              { return "fake-1.0" }
func (f *fakeRunner) Detect(string) (bool, string) { return f.detect, "fake" }

func (f *fakeRunner) Run(ctx context.Context, opts RunOpts) (string, error) {
	select {
	case <-time.After(f.delay):
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if f.failErr != nil {
		return "", f.failErr
	}
	dir, err := os.MkdirTemp("", "fake-scan-")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, f.name+".sarif")
	results := make([]map[string]any, 0, f.findings)
	for i := 0; i < f.findings; i++ {
		results = append(results, map[string]any{
			"ruleId":  fmt.Sprintf("python.security.fake-%d", i),
			"level":   "error",
			"message": map[string]string{"text": "fake finding"},
			"locations": []map[string]any{{
				"physicalLocation": map[string]any{
					"artifactLocation": map[string]string{"uri": "fake.py"},
					"region":           map[string]int{"startLine": 1},
				},
			}},
		})
	}
	doc := map[string]any{
		"runs": []map[string]any{{
			"tool":    map[string]any{"driver": map[string]any{"name": f.name}},
			"results": results,
		}},
	}
	data, _ := json.Marshal(doc)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func TestRunAllParallelTiming(t *testing.T) {
	// three runners each sleeping 300ms: parallel ≈ 300ms, serial = 900ms
	rs := []Runner{
		&fakeRunner{name: "a", delay: 300 * time.Millisecond, detect: true, findings: 1},
		&fakeRunner{name: "b", delay: 300 * time.Millisecond, detect: true, findings: 1},
		&fakeRunner{name: "c", delay: 300 * time.Millisecond, detect: true, findings: 1},
	}
	start := time.Now()
	outcomes := RunAll(context.Background(), rs, RunOpts{RepoRoot: "/repo"})
	elapsed := time.Since(start)

	if elapsed > 600*time.Millisecond {
		t.Errorf("wall clock %v looks serial — want ≈ max(300ms), not sum(900ms)", elapsed)
	}
	if elapsed < 250*time.Millisecond {
		t.Errorf("wall clock %v too fast — runners may not have run", elapsed)
	}
	total := 0
	for _, oc := range outcomes {
		if oc.Err != nil {
			t.Errorf("%s: %v", oc.Runner, oc.Err)
		}
		total += len(oc.Findings)
	}
	if total != 3 {
		t.Errorf("expected 3 findings total, got %d", total)
	}
}

func TestRunAllFailureIsolation(t *testing.T) {
	rs := []Runner{
		&fakeRunner{name: "good", delay: 10 * time.Millisecond, detect: true, findings: 2},
		&fakeRunner{name: "bad", delay: 10 * time.Millisecond, detect: true, failErr: fmt.Errorf("boom")},
		&fakeRunner{name: "na", detect: false},
	}
	outcomes := RunAll(context.Background(), rs, RunOpts{RepoRoot: "/repo"})
	findings, warnings, ranOK, failed := Summarize(outcomes)

	if ranOK != 1 {
		t.Errorf("ranOK = %d, want 1", ranOK)
	}
	if failed != 1 {
		t.Errorf("failed = %d, want 1", failed)
	}
	if len(findings) != 2 {
		t.Errorf("findings = %d, want 2 (failure must not kill other results)", len(findings))
	}
	// n/a skips are silent (no noise on repos a scanner doesn't apply
	// to) — only the error should warn
	if len(warnings) != 1 {
		t.Errorf("warnings = %d, want 1 (error only; n/a skip is silent): %v", len(warnings), warnings)
	}
}

func TestZizmorDetect(t *testing.T) {
	// no workflows dir -> skip
	dir := t.TempDir()
	ok, _ := NewZizmor().Detect(dir)
	if ok {
		t.Error("zizmor should not detect repo without .github/workflows")
	}
	// with workflows dir -> detect
	if err := os.MkdirAll(filepath.Join(dir, ".github", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	ok, _ = NewZizmor().Detect(dir)
	if !ok {
		t.Error("zizmor should detect repo with .github/workflows")
	}
}

func TestSummarizeAllFailed(t *testing.T) {
	oc := []Outcome{
		{Runner: "a", Err: fmt.Errorf("x")},
		{Runner: "b", Err: fmt.Errorf("y")},
	}
	_, _, ranOK, failed := Summarize(oc)
	if ranOK != 0 || failed != 2 {
		t.Errorf("ranOK=%d failed=%d, want 0/2", ranOK, failed)
	}
}
