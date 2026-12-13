package baseline

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Eng-Elias/codetective/internal/model"
)

func finding(fp, path string, line int, sev model.Severity) model.Finding {
	return model.Finding{
		Fingerprint: fp,
		RuleIDs:     []string{"test.rule"},
		Severity:    sev,
		Path:        path,
		Line:        line,
		Message:     "test finding " + fp,
	}
}

func TestTwoRunDelta(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)

	// run 1: findings A and B
	run1 := []model.Finding{
		finding("fpv1:aaa", "a.go", 1, model.SeverityHigh),
		finding("fpv1:bbb", "b.go", 2, model.SeverityLow),
	}
	s1 := FromFindings(run1, "sha1", &Store{Findings: []Entry{}})
	if err := Save(path, s1); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// run 2: B still present, A fixed, C introduced
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	run2 := []model.Finding{
		finding("fpv1:bbb", "b.go", 2, model.SeverityLow),
		finding("fpv1:ccc", "c.go", 3, model.SeverityMedium),
	}
	d := loaded.Compare(run2)
	if len(d.New) != 1 || d.New[0].Fingerprint != "fpv1:ccc" {
		t.Fatalf("New = %+v, want [fpv1:ccc]", d.New)
	}
	if len(d.Existing) != 1 || d.Existing[0].Fingerprint != "fpv1:bbb" {
		t.Fatalf("Existing = %+v, want [fpv1:bbb]", d.Existing)
	}
	if len(d.Fixed) != 1 || d.Fixed[0].Fingerprint != "fpv1:aaa" {
		t.Fatalf("Fixed = %+v, want [fpv1:aaa]", d.Fixed)
	}

	// persist run 2: A's entry is gone so a regression reappears as new
	s2 := FromFindings(run2, "sha2", loaded)
	if len(s2.Findings) != 2 {
		t.Fatalf("store findings = %d, want 2 (fixed dropped)", len(s2.Findings))
	}
	for _, e := range s2.Findings {
		if e.Fingerprint == "fpv1:bbb" && e.FirstSeen != "sha1" {
			t.Errorf("bbb FirstSeen = %q, want sha1 carried over", e.FirstSeen)
		}
		if e.LastSeen != "sha2" {
			t.Errorf("LastSeen = %q, want sha2", e.LastSeen)
		}
	}
}

func TestVerdictRememberedAcrossRuns(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)

	// run 1: triage drops finding X
	drop := model.Verdict{Decision: model.VerdictDrop, Confidence: 0.9, Model: "m1", PromptHash: "h1"}
	f1 := finding("fpv1:xxx", "x.go", 5, model.SeverityHigh)
	f1.Verdict = &drop
	s1 := FromFindings([]model.Finding{f1}, "sha1", &Store{Findings: []Entry{}})
	if err := Save(path, s1); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// run 2: triage off — finding has no verdict; baseline restores drop
	loaded, _ := Load(path)
	findings := []model.Finding{finding("fpv1:xxx", "x.go", 5, model.SeverityHigh)}
	if n := RestoreVerdicts(findings, loaded); n != 1 {
		t.Fatalf("RestoreVerdicts = %d, want 1", n)
	}
	if !findings[0].Dropped() {
		t.Fatal("restored finding should be dropped")
	}
	if findings[0].Verdict.Model != "m1" {
		t.Errorf("verdict model = %q, want m1", findings[0].Verdict.Model)
	}

	// fresh verdict wins over remembered one
	keep := model.Verdict{Decision: model.VerdictKeep, Confidence: 0.8}
	findings[0].Verdict = &keep
	if n := RestoreVerdicts(findings, loaded); n != 0 {
		t.Fatalf("RestoreVerdicts overwrote fresh verdict, n=%d", n)
	}
	if findings[0].Verdict.Decision != model.VerdictKeep {
		t.Error("fresh verdict was overwritten")
	}
}

func TestFingerprintDriftOnRename(t *testing.T) {
	// path is part of fpv1 — a rename legitimately produces a "new"
	// finding and a "fixed" one. Documented behavior.
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	s1 := FromFindings([]model.Finding{
		finding("fpv1:old", "old/name.go", 10, model.SeverityHigh),
	}, "sha1", &Store{Findings: []Entry{}})
	_ = Save(path, s1)
	loaded, _ := Load(path)

	// simulate post-rename finding: same rule/line, new path+fp
	f := finding("fpv1:new", "new/name.go", 10, model.SeverityHigh)
	d := loaded.Compare([]model.Finding{f})
	if len(d.New) != 1 || len(d.Fixed) != 1 {
		t.Fatalf("rename should yield 1 new + 1 fixed, got new=%d fixed=%d",
			len(d.New), len(d.Fixed))
	}
}

func TestIgnoreLifecycle(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)

	// run 1: two findings persisted
	run1 := []model.Finding{
		finding("fpv1:aaa", "a.go", 1, model.SeverityHigh),
		finding("fpv1:bbb", "b.go", 2, model.SeverityLow),
	}
	s1 := FromFindings(run1, "sha1", &Store{Findings: []Entry{}})
	if err := Save(path, s1); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// '@codetective ignore fpv1:aaa' upserts the marker
	if err := Ignore(path, "fpv1:aaa", "sha2"); err != nil {
		t.Fatalf("Ignore: %v", err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if ig := IgnoredFPs(loaded); len(ig) != 1 || !ig["fpv1:aaa"] {
		t.Fatalf("IgnoredFPs = %v", ig)
	}

	// run 2: scanner still reports both; WithoutIgnored hides aaa
	current := []model.Finding{
		finding("fpv1:aaa", "a.go", 1, model.SeverityHigh),
		finding("fpv1:bbb", "b.go", 2, model.SeverityLow),
	}
	filtered := WithoutIgnored(current, loaded)
	if len(filtered) != 1 || filtered[0].Fingerprint != "fpv1:bbb" {
		t.Fatalf("WithoutIgnored = %+v", filtered)
	}

	// ignored entries must not count as "fixed" — suppressed ≠ resolved
	d := loaded.Compare(filtered)
	for _, e := range d.Fixed {
		if e.Fingerprint == "fpv1:aaa" {
			t.Fatal("ignored finding reported as fixed")
		}
	}

	// run 2 baseline save keeps the marker even though aaa was filtered
	s2 := FromFindings(filtered, "sha2", loaded)
	found := false
	for _, e := range s2.Findings {
		if e.Fingerprint == "fpv1:aaa" && e.Ignored {
			found = true
		}
	}
	if !found {
		t.Fatal("ignore marker not carried into next baseline")
	}
}

func TestLoadMissingAndCorrupt(t *testing.T) {
	dir := t.TempDir()
	s, err := Load(filepath.Join(dir, "nope.json"))
	if err != nil {
		t.Fatalf("Load missing: %v", err)
	}
	if len(s.Findings) != 0 || s.Version != Version {
		t.Fatalf("empty store = %+v", s)
	}

	bad := filepath.Join(dir, "bad.json")
	os.WriteFile(bad, []byte("{not json"), 0o644)
	if _, err := Load(bad); err == nil {
		t.Fatal("expected parse error on corrupt baseline")
	}
}

func TestTriageDrift(t *testing.T) {
	s := &Store{TriageModel: "old-model", PromptHash: "oldhash"}
	f := finding("fpv1:z", "z.go", 1, model.SeverityLow)
	f.Verdict = &model.Verdict{Decision: model.VerdictKeep, Model: "new-model", PromptHash: "newhash"}
	sm, sh, cm, ch := s.TriageDrift([]model.Finding{f})
	if sm != "old-model" || cm != "new-model" || sh != "oldhash" || ch != "newhash" {
		t.Fatalf("drift = %q %q %q %q", sm, sh, cm, ch)
	}
}

func TestLoadGit(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	run("config", "user.email", "t@t")
	run("config", "user.name", "t")
	os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	content := `{"version":1,"updated_at":"2025-01-01T00:00:00Z","findings":[]}` + "\n"
	os.WriteFile(filepath.Join(dir, "sub", FileName), []byte(content), 0o644)
	run("add", ".")
	run("commit", "-qm", "baseline")

	s, err := LoadGit(dir, "HEAD", "sub/"+FileName)
	if err != nil {
		t.Fatalf("LoadGit: %v", err)
	}
	if s.Version != Version {
		t.Fatalf("version = %d", s.Version)
	}

	// missing file at ref → error
	if _, err := LoadGit(dir, "HEAD", "nope.json"); err == nil {
		t.Fatal("expected error for missing baseline at ref")
	}
	// absolute path rejected
	if _, err := LoadGit(dir, "HEAD", "/etc/passwd"); err == nil {
		t.Fatal("expected error for absolute path")
	}
}
