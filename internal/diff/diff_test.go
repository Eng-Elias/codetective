package diff

import (
	"testing"

	"github.com/Eng-Elias/codetective/internal/model"
)

const sampleDiff = `diff --git a/app.py b/app.py
index 111..222 100644
--- a/app.py
+++ b/app.py
@@ -10,0 +11,3 @@ def f():
+new line 11
+new line 12
+new line 13
@@ -30,0 +34 @@ def g():
+added at 34
diff --git a/old.py b/renamed.py
similarity index 90%
rename from old.py
rename to renamed.py
--- a/old.py
+++ b/renamed.py
@@ -0,0 +5,2 @@ x():
+r5
+r6
diff --git a/deleted.py b/deleted.py
--- a/deleted.py
+++ /dev/null
@@ -1,2 +0,0 @@
-gone
-gone2
diff --git a/pure_del.py b/pure_del.py
--- a/pure_del.py
+++ b/pure_del.py
@@ -5,2 +4,0 @@
-del1
-del2
`

func TestParseDiff(t *testing.T) {
	m := Parse(sampleDiff)

	// app.py: ranges 11-13 and 34-34
	if !m.Contains("app.py", 11, 0) || !m.Contains("app.py", 13, 0) || !m.Contains("app.py", 34, 0) {
		t.Error("app.py added lines should be in scope")
	}
	if m.Contains("app.py", 10, 0) || m.Contains("app.py", 14, 0) {
		t.Error("lines outside hunks must be out of scope (strict)")
	}
	// context_lines widens scope
	if !m.Contains("app.py", 14, 1) {
		t.Error("context_lines=1 should include line 14 (adjacent to hunk)")
	}
	if m.Contains("app.py", 15, 1) {
		t.Error("context_lines=1 must not reach line 15")
	}

	// renames: both old and new paths map to the new ranges
	if !m.Contains("renamed.py", 5, 0) {
		t.Error("renamed.py line 5 should be in scope")
	}
	if !m.Contains("old.py", 6, 0) {
		t.Error("old.py (rename source) should map to same ranges")
	}

	// pure deletion file: no added lines → file absent
	if _, ok := m["pure_del.py"]; ok {
		t.Error("pure-deletion hunks produce no added lines — file must be absent")
	}
	if _, ok := m["deleted.py"]; ok {
		t.Error("deleted file must not appear in map")
	}

	files := m.Files()
	if len(files) != 3 { // app.py, renamed.py, old.py
		t.Errorf("files = %v, want 3 entries", files)
	}
}

func TestParseQuotedPaths(t *testing.T) {
	// git C-quotes paths with spaces/special chars
	diff := "diff --git \"a/my file.py\" \"b/my file.py\"\n" +
		"--- \"a/my file.py\"\n" +
		"+++ \"b/my file.py\"\n" +
		"@@ -0,0 +3,2 @@\n" +
		"+x\n+y\n"
	m := Parse(diff)
	if !m.Contains("my file.py", 3, 0) {
		t.Errorf("quoted path should parse: map=%v", m)
	}
}

func TestFilterFindings(t *testing.T) {
	m := Parse(sampleDiff)
	findings := []model.Finding{
		{Path: "app.py", Line: 12, Severity: model.SeverityHigh},
		{Path: "app.py", Line: 50, Severity: model.SeverityHigh},      // outside diff
		{Path: "untouched.py", Line: 1, Severity: model.SeverityHigh}, // file not in diff
		{Path: "renamed.py", Line: 5, Severity: model.SeverityHigh},
		{Path: "app.py", Line: 0, Severity: model.SeverityHigh}, // file-level finding
	}
	out := FilterFindings(findings, m, 0)
	if len(out) != 3 {
		t.Fatalf("want 3 findings in scope, got %d: %v", len(out), out)
	}
	for _, f := range out {
		if f.Path == "untouched.py" || (f.Path == "app.py" && f.Line == 50) {
			t.Errorf("out-of-scope finding leaked: %s:%d", f.Path, f.Line)
		}
	}

	// with context lines, line 14-adjacent logic already covered; strictness default
	out = FilterFindings(findings, m, 40)
	if len(out) != 4 { // line 50 now within 34+40 range
		t.Errorf("wide context should include more findings, got %d", len(out))
	}
}
