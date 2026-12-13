package sarif

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Eng-Elias/codetective/internal/model"
)

func writeSrc(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestNosemInlineBare(t *testing.T) {
	root := t.TempDir()
	writeSrc(t, root, "a.go", "package a\n\nvar x = 1 // nosemgrep\nvar y = 2\n")
	findings := []model.Finding{
		{Path: "a.go", Line: 3, RuleIDs: []string{"opengrep:go.security.x"}},
		{Path: "a.go", Line: 4, RuleIDs: []string{"opengrep:go.security.x"}},
	}
	out := suppressNosem(findings, root)
	if len(out) != 1 || out[0].Line != 4 {
		t.Fatalf("out = %+v", out)
	}
}

func TestNosemPreviousLine(t *testing.T) {
	root := t.TempDir()
	writeSrc(t, root, "a.py", "# header\n# nosemgrep\npassword = \"x\"\nother = 1\n")
	findings := []model.Finding{
		{Path: "a.py", Line: 3, RuleIDs: []string{"trivy:AVD-1"}},
		{Path: "a.py", Line: 4, RuleIDs: []string{"trivy:AVD-1"}},
	}
	out := suppressNosem(findings, root)
	if len(out) != 1 || out[0].Line != 4 {
		t.Fatalf("out = %+v", out)
	}
}

func TestNosemRuleIDList(t *testing.T) {
	root := t.TempDir()
	writeSrc(t, root, "a.go", "x := f() // nosemgrep: go.security.exec-sh-c\ny := g() // nosemgrep: other.rule\n")
	findings := []model.Finding{
		// matches listed id → suppressed
		{Path: "a.go", Line: 1, RuleIDs: []string{"opengrep:go.security.exec-sh-c"}},
		// different rule than listed → kept
		{Path: "a.go", Line: 2, RuleIDs: []string{"opengrep:go.security.exec-sh-c"}},
	}
	out := suppressNosem(findings, root)
	if len(out) != 1 || out[0].Line != 2 {
		t.Fatalf("out = %+v", out)
	}
}

func TestNosemNoFalsePositives(t *testing.T) {
	root := t.TempDir()
	// code containing the word but no comment marker → no suppression
	writeSrc(t, root, "a.go", "var nosemgrep = 1\nvar y = nosemgrep // trailing mention\n")
	findings := []model.Finding{
		{Path: "a.go", Line: 1, RuleIDs: []string{"r"}},
		{Path: "a.go", Line: 2, RuleIDs: []string{"r"}},
	}
	out := suppressNosem(findings, root)
	if len(out) != 2 {
		t.Fatalf("out = %+v — should keep both", out)
	}
}

func TestNosemCommentOnlyRequiresMarker(t *testing.T) {
	root := t.TempDir()
	// previous line has code + nosem → must NOT suppress next line
	writeSrc(t, root, "a.go", "x := 1 // nosemgrep\ny := 2\n")
	findings := []model.Finding{{Path: "a.go", Line: 2, RuleIDs: []string{"r"}}}
	out := suppressNosem(findings, root)
	if len(out) != 1 {
		t.Fatal("code+comment prev line should not suppress next line")
	}
}

func TestNosemUnreadableFileKeepsFinding(t *testing.T) {
	findings := []model.Finding{{Path: "missing.go", Line: 3, RuleIDs: []string{"r"}}}
	out := suppressNosem(findings, t.TempDir())
	if len(out) != 1 {
		t.Fatal("unreadable file must fail open")
	}
}

func TestNosemNoRepoRoot(t *testing.T) {
	findings := []model.Finding{{Path: "a.go", Line: 1, RuleIDs: []string{"r"}}}
	if out := suppressNosem(findings, ""); len(out) != 1 {
		t.Fatal("empty repoRoot should skip filtering")
	}
}

func TestNosemParseEndToEnd(t *testing.T) {
	root := t.TempDir()
	writeSrc(t, root, "app.py", "import os\n\nKEY = \"sk-123\" // nosemgrep\nOTHER = eval(input())\n")
	sarifJSON := `{"runs":[{"tool":{"driver":{"name":"opengrep","rules":[{"id":"go.security.exec-sh-c"}]}},"results":[
		{"ruleId":"go.security.exec-sh-c","level":"error","message":{"text":"m1"},"locations":[{"physicalLocation":{"artifactLocation":{"uri":"app.py"},"region":{"startLine":3}}}]},
		{"ruleId":"go.security.exec-sh-c","level":"error","message":{"text":"m2"},"locations":[{"physicalLocation":{"artifactLocation":{"uri":"app.py"},"region":{"startLine":4}}}]}
	]}]}`
	findings, err := Parse([]byte(sarifJSON), "opengrep", root)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Line != 4 {
		t.Fatalf("findings = %+v", findings)
	}
}
