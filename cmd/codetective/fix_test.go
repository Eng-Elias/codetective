package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Eng-Elias/codetective/internal/model"
	"github.com/Eng-Elias/codetective/internal/patch"
)

func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "t@t"},
		{"config", "user.name", "t"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestGitOutAndDirtyCheck(t *testing.T) {
	root := gitRepo(t)
	inside, err := gitOut(root, "rev-parse", "--is-inside-work-tree")
	if err != nil || inside != "true" {
		t.Fatalf("inside = %q err=%v", inside, err)
	}
	status, err := gitOut(root, "status", "--porcelain")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(status) != "" {
		t.Fatalf("fresh repo should be clean, got %q", status)
	}
	writeFile(t, root, "a.txt", "x")
	status, _ = gitOut(root, "status", "--porcelain")
	if strings.TrimSpace(status) == "" {
		t.Fatal("untracked file should dirty the tree")
	}
}

func TestApplyFixesSingleFile(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "app.py", "line1\nbad()\nline3\n")
	d := `--- a/app.py
+++ b/app.py
@@ -1,3 +1,3 @@
 line1
-bad()
+good()
 line3
`
	f := model.Finding{Path: "app.py", Line: 2, Severity: model.SeverityHigh, Message: "m",
		SuggestedFix: &model.Fix{Diff: d, Summary: "s"}}
	results := applyFixes(root, []fixItem{{finding: f, diff: d}}, false)
	if len(results) != 1 || results[0].status != "applied" {
		t.Fatalf("results = %+v", results)
	}
	data, _ := os.ReadFile(filepath.Join(root, "app.py"))
	if string(data) != "line1\ngood()\nline3\n" {
		t.Fatalf("content = %q", data)
	}
}

func TestApplyFixesSerializedSameFile(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.go", "one\ntwo\nthree\nfour\nfive\n")
	d1 := `--- a/a.go
+++ b/a.go
@@ -1,3 +1,3 @@
 one
-two
+TWO
 three
`
	d2 := `--- a/a.go
+++ b/a.go
@@ -4,2 +4,2 @@
 four
-five
+FIVE
`
	f1 := model.Finding{Path: "a.go", Line: 2, SuggestedFix: &model.Fix{Diff: d1}}
	f2 := model.Finding{Path: "a.go", Line: 5, SuggestedFix: &model.Fix{Diff: d2}}
	results := applyFixes(root, []fixItem{{f1, d1}, {f2, d2}}, false)
	applied := 0
	for _, r := range results {
		if r.status == "applied" {
			applied++
		}
	}
	if applied != 2 {
		t.Fatalf("applied = %d, results=%+v", applied, results)
	}
	data, _ := os.ReadFile(filepath.Join(root, "a.go"))
	want := "one\nTWO\nthree\nfour\nFIVE\n"
	if string(data) != want {
		t.Fatalf("content = %q want %q", data, want)
	}
}

func TestApplyFixesStaleFailsLoudly(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.go", "completely\ndifferent\ncontent\n")
	d := `--- a/a.go
+++ b/a.go
@@ -1,3 +1,3 @@
 one
-two
+TWO
 three
`
	f := model.Finding{Path: "a.go", Line: 2, SuggestedFix: &model.Fix{Diff: d}}
	results := applyFixes(root, []fixItem{{f, d}}, false)
	if len(results) != 1 || results[0].status != "failed" {
		t.Fatalf("results = %+v", results)
	}
	if !strings.Contains(results[0].reason, "context not found") {
		t.Fatalf("reason = %q", results[0].reason)
	}
	// file untouched
	data, _ := os.ReadFile(filepath.Join(root, "a.go"))
	if string(data) != "completely\ndifferent\ncontent\n" {
		t.Fatal("file was modified despite failed patch")
	}
}

func TestApplyFixesDryRunWritesNothing(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.go", "bad()\n")
	d := `--- a/a.go
+++ b/a.go
@@ -1 +1 @@
-bad()
+good()
`
	f := model.Finding{Path: "a.go", Line: 1, SuggestedFix: &model.Fix{Diff: d}}
	results := applyFixes(root, []fixItem{{f, d}}, true)
	if results[0].status != "dry-run" {
		t.Fatalf("status = %q", results[0].status)
	}
	data, _ := os.ReadFile(filepath.Join(root, "a.go"))
	if string(data) != "bad()\n" {
		t.Fatal("dry-run wrote the file")
	}
}

func TestApplyFixesNewFile(t *testing.T) {
	root := t.TempDir()
	d := `--- /dev/null
+++ b/new.go
@@ -0,0 +1,2 @@
+package new
+
`
	f := model.Finding{Path: "new.go", Line: 0, SuggestedFix: &model.Fix{Diff: d}}
	results := applyFixes(root, []fixItem{{f, d}}, false)
	if results[0].status != "applied" {
		t.Fatalf("results = %+v", results)
	}
	data, err := os.ReadFile(filepath.Join(root, "new.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "package new") {
		t.Fatalf("content = %q", data)
	}
}

func TestCheckFindingResolved(t *testing.T) {
	orig := model.Finding{
		Fingerprint: "fpv1:abc", Path: "a.go", Line: 10,
		RuleIDs: []string{"r1"}, Scanners: []string{"opengrep"},
	}
	// same fingerprint → present
	if got := checkFindingResolved(orig, []model.Finding{{Fingerprint: "fpv1:abc", Path: "a.go", Line: 10}}); got != "present" {
		t.Fatalf("fingerprint match: %q", got)
	}
	// same path+rule, line shifted +3 → present
	shifted := model.Finding{Path: "a.go", Line: 13, RuleIDs: []string{"r1"}}
	if got := checkFindingResolved(orig, []model.Finding{shifted}); got != "present" {
		t.Fatalf("shifted match: %q", got)
	}
	// gone → resolved
	if got := checkFindingResolved(orig, nil); got != "resolved" {
		t.Fatalf("empty rescan: %q", got)
	}
	// ai-review finding → unverifiable even when absent
	aiF := model.Finding{Path: "b.go", Line: 1, Scanners: []string{"ai-review"}}
	if got := checkFindingResolved(aiF, nil); got != "unverifiable" {
		t.Fatalf("ai finding: %q", got)
	}
}

func TestPatchForPath(t *testing.T) {
	fps := []patch.FilePatch{{NewPath: "a.go"}, {NewPath: "b.go"}}
	if !patchForPath(fps, "b.go") || patchForPath(fps, "c.go") {
		t.Fatal("patchForPath wrong")
	}
}
