// Package e2e builds the real binary and snapshot-tests the report
// against a fixture repo with known findings.
package e2e

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "update golden snapshots")

func TestReportSnapshot(t *testing.T) {
	root := repoRoot(t)
	bin := filepath.Join(t.TempDir(), "codetective")

	// build the real binary
	build := exec.Command("go", "build", "-o", bin, "./cmd/codetective")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	fixture := filepath.Join(root, "e2e", "fixtures", "vulnapp")

	// scan opengrep only — trivy/zizmor hit network/db and aren't
	// deterministic across environments
	scan := exec.Command(bin, "scan", fixture, "--scanners", "opengrep", "--fail-on", "never", "--full-scan", "--publish", "none")
	scan.Dir = root // rules dir resolution: cwd/rules fallback
	out, err := scan.CombinedOutput()
	if err != nil {
		t.Fatalf("scan failed: %v\n%s", err, out)
	}
	report := string(out)

	golden := filepath.Join(root, "e2e", "testdata", "report_vulnapp.md.golden")
	if *update {
		os.MkdirAll(filepath.Dir(golden), 0o755)
		if err := os.WriteFile(golden, []byte(report), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Log("golden updated")
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("golden missing — run with -update first: %v", err)
	}
	if report != string(want) {
		t.Errorf("report drifted from snapshot.\n--- got ---\n%s\n--- want ---\n%s", report, want)
	}

	// key content assertions (guards against vacuous goldens)
	for _, expect := range []string{
		"## 🔍 Scan Report",
		"pickle-deserialize",
		"hardcoded-password",
		"iterrows",
		"tools: opengrep",
	} {
		if !strings.Contains(report, expect) {
			t.Errorf("report missing expected content %q", expect)
		}
	}
}

func TestExitCodes(t *testing.T) {
	root := repoRoot(t)
	bin := filepath.Join(t.TempDir(), "codetective")
	build := exec.Command("go", "build", "-o", bin, "./cmd/codetective")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	fixture := filepath.Join(root, "e2e", "fixtures", "vulnapp")

	// findings exist at high → default fail_on=high → exit 1
	scan := exec.Command(bin, "scan", fixture, "--scanners", "opengrep", "--full-scan", "--publish", "none")
	scan.Dir = root
	scan.Run()
	if scan.ProcessState.ExitCode() != 1 {
		t.Errorf("fixture with findings should exit 1, got %d", scan.ProcessState.ExitCode())
	}

	// fail-on never → exit 0
	scan2 := exec.Command(bin, "scan", fixture, "--scanners", "opengrep", "--fail-on", "never", "--full-scan", "--publish", "none")
	scan2.Dir = root
	scan2.Run()
	if scan2.ProcessState.ExitCode() != 0 {
		t.Errorf("--fail-on never should exit 0, got %d", scan2.ProcessState.ExitCode())
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	// e2e/ is one level below the module root
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(wd)
}
