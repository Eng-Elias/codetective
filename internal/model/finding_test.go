package model

import "testing"

func mk(cat Category, sev Severity, path string, line int, scanner, rule string) Finding {
	return Finding{
		RuleIDs:  []string{scanner + ":" + rule},
		Severity: sev,
		Category: cat,
		Path:     path,
		Line:     line,
		Message:  "x",
		Scanners: []string{scanner},
	}
}

func TestDedupeCrossScannerSameLine(t *testing.T) {
	// same secret found by two scanners at same file:line → one finding,
	// both scanners in provenance, worst severity kept
	in := []Finding{
		mk(CategorySecrets, SeverityMedium, ".env", 2, "opengrep", "python.security.hardcoded-password"),
		mk(CategorySecrets, SeverityCritical, ".env", 2, "trivy", "github-pat"),
	}
	out := Dedupe(in)
	if len(out) != 1 {
		t.Fatalf("want 1 merged finding, got %d", len(out))
	}
	f := out[0]
	if len(f.Scanners) != 2 {
		t.Errorf("scanners = %v, want both", f.Scanners)
	}
	if f.Severity != SeverityCritical {
		t.Errorf("severity = %q, want critical (worst kept)", f.Severity)
	}
	if len(f.RuleIDs) != 2 {
		t.Errorf("rule_ids = %v, want both merged", f.RuleIDs)
	}
}

func TestDedupeDepsKeepRuleGranularity(t *testing.T) {
	// two different CVEs at the same file:line must NOT merge —
	// different fixes per finding
	in := []Finding{
		mk(CategoryDeps, SeverityHigh, "go.mod", 5, "trivy", "CVE-2024-0001"),
		mk(CategoryDeps, SeverityMedium, "go.mod", 5, "trivy", "CVE-2024-0002"),
	}
	out := Dedupe(in)
	if len(out) != 2 {
		t.Fatalf("deps must not merge across rules: got %d, want 2", len(out))
	}
}

func TestDedupeSecurityMergesSameLine(t *testing.T) {
	// several SAST rules on one line = same underlying issue (research finding)
	in := []Finding{
		mk(CategorySecurity, SeverityHigh, "app.py", 11, "opengrep", "python.security.sqli-fstring"),
		mk(CategorySecurity, SeverityMedium, "app.py", 11, "opengrep", "python.security.sqli-format"),
	}
	out := Dedupe(in)
	if len(out) != 1 {
		t.Fatalf("sast same-line must merge: got %d, want 1", len(out))
	}
	if len(out[0].RuleIDs) != 2 {
		t.Errorf("rule_ids = %v, want both", out[0].RuleIDs)
	}
}

func TestDedupeDifferentLinesKept(t *testing.T) {
	in := []Finding{
		mk(CategorySecurity, SeverityHigh, "app.py", 11, "opengrep", "python.security.x"),
		mk(CategorySecurity, SeverityHigh, "app.py", 12, "opengrep", "python.security.x"),
	}
	if out := Dedupe(in); len(out) != 2 {
		t.Fatalf("different lines must not merge: got %d", len(out))
	}
}

func TestFingerprintStable(t *testing.T) {
	in := []Finding{
		mk(CategorySecurity, SeverityHigh, "app.py", 11, "opengrep", "python.security.x"),
	}
	a := Dedupe(in)[0].Fingerprint
	b := Dedupe(in)[0].Fingerprint
	if a != b {
		t.Error("fingerprint not stable across runs")
	}
	if len(a) < 10 || a[:5] != "fpv1:" {
		t.Errorf("fingerprint = %q, want fpv1: prefix", a)
	}
	// location change → fingerprint change
	in2 := []Finding{
		mk(CategorySecurity, SeverityHigh, "app.py", 12, "opengrep", "python.security.x"),
	}
	if Dedupe(in2)[0].Fingerprint == a {
		t.Error("fingerprint did not change with line")
	}
	// rule change at same location in merged category → SAME fingerprint
	// (rules don't participate in fp for location-merged categories)
	in3 := []Finding{
		mk(CategorySecurity, SeverityHigh, "app.py", 11, "opengrep", "python.security.other"),
	}
	if Dedupe(in3)[0].Fingerprint != a {
		t.Error("fpv1 should be location+category based, rule-independent for sast")
	}
}

func TestFingerprintRuleGranularNoCollision(t *testing.T) {
	// two different ci/iac findings on the SAME line must have different
	// fingerprints — they are different issues (zizmor case: unpinned-uses
	// vs artipacked both on ci.yml:13)
	in := []Finding{
		mk(CategoryCI, SeverityHigh, "ci.yml", 13, "zizmor", "unpinned-uses"),
		mk(CategoryCI, SeverityMedium, "ci.yml", 13, "zizmor", "artipacked"),
	}
	out := Dedupe(in)
	if len(out) != 2 {
		t.Fatalf("different rules must not merge: got %d", len(out))
	}
	if out[0].Fingerprint == out[1].Fingerprint {
		t.Error("rule-granular fingerprints collided on same line")
	}
	// but same rule same line = same fingerprint (stable identity)
	in2 := []Finding{
		mk(CategoryCI, SeverityHigh, "ci.yml", 13, "zizmor", "unpinned-uses"),
	}
	if Dedupe(in2)[0].Fingerprint != out[0].Fingerprint && Dedupe(in2)[0].Fingerprint != out[1].Fingerprint {
		// must match whichever one is unpinned-uses
		for _, f := range out {
			if f.RuleIDs[0] == "zizmor:unpinned-uses" && Dedupe(in2)[0].Fingerprint != f.Fingerprint {
				t.Error("same finding fingerprint unstable")
			}
		}
	}
}

func TestSortDeterministic(t *testing.T) {
	in := []Finding{
		mk(CategorySecurity, SeverityLow, "z.py", 2, "opengrep", "r"),
		mk(CategorySecurity, SeverityHigh, "b.py", 5, "opengrep", "r"),
		mk(CategorySecurity, SeverityHigh, "a.py", 9, "opengrep", "r"),
		mk(CategorySecurity, SeverityCritical, "z.py", 1, "opengrep", "r"),
		mk(CategorySecurity, SeverityHigh, "a.py", 3, "opengrep", "r"),
	}
	out := Dedupe(in)
	want := []struct {
		sev  Severity
		path string
		line int
	}{
		{SeverityCritical, "z.py", 1},
		{SeverityHigh, "a.py", 3},
		{SeverityHigh, "a.py", 9},
		{SeverityHigh, "b.py", 5},
		{SeverityLow, "z.py", 2},
	}
	if len(out) != len(want) {
		t.Fatalf("got %d findings, want %d", len(out), len(want))
	}
	for i, w := range want {
		if out[i].Severity != w.sev || out[i].Path != w.path || out[i].Line != w.line {
			t.Errorf("pos %d = %v %s:%d, want %v %s:%d",
				i, out[i].Severity, out[i].Path, out[i].Line, w.sev, w.path, w.line)
		}
	}
}
