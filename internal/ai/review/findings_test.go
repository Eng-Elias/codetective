package review

import (
	"strings"
	"testing"

	"github.com/Eng-Elias/codetective/internal/model"
)

func TestParseFindingsBareArray(t *testing.T) {
	fs, err := parseFindings(`[{"path":"a.go","line":3,"severity":"high","message":"sqli"}]`)
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 1 || fs[0].Path != "a.go" || fs[0].Line != 3 {
		t.Fatalf("findings = %+v", fs)
	}
}

func TestParseFindingsObject(t *testing.T) {
	fs, err := parseFindings(`{"findings":[{"path":"b.go","line":1,"severity":"low","message":"m"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 1 {
		t.Fatalf("findings = %+v", fs)
	}
}

func TestParseFindingsEmpty(t *testing.T) {
	fs, err := parseFindings(`{"findings": []}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 0 {
		t.Fatalf("expected empty, got %+v", fs)
	}
}

func TestParseFindingsFencedAndProse(t *testing.T) {
	content := "Here is my review.\n\n```json\n{\"findings\":[{\"path\":\"c.go\",\"line\":9,\"severity\":\"medium\",\"message\":\"bug\"}]}\n```\n\nHope this helps!"
	fs, err := parseFindings(content)
	if err != nil {
		t.Fatalf("fenced: %v", err)
	}
	if len(fs) != 1 || fs[0].Path != "c.go" {
		t.Fatalf("findings = %+v", fs)
	}
}

func TestParseFindingsGarbage(t *testing.T) {
	if _, err := parseFindings("no json here at all"); err == nil {
		t.Fatal("expected error on garbage")
	}
}

func TestToFinding(t *testing.T) {
	skill := Skill{ID: "security", Category: model.CategorySecurity}
	f, err := (rawFinding{
		Path: "  ./src/app.go ", Line: 12, Severity: "HIGH",
		Message: "SQL injection", Suggestion: "use parameterized query",
	}).toFinding(skill)
	if err != nil {
		t.Fatal(err)
	}
	if f.Path != "src/app.go" || f.Line != 12 || f.Severity != model.SeverityHigh {
		t.Fatalf("finding = %+v", f)
	}
	if f.Category != model.CategorySecurity {
		t.Errorf("category = %q", f.Category)
	}
	if f.RuleIDs[0] != "ai-review:security" || f.Scanners[0] != "ai-review" {
		t.Errorf("provenance = %v / %v", f.RuleIDs, f.Scanners)
	}
	if f.Snippet != "use parameterized query" {
		t.Errorf("snippet = %q", f.Snippet)
	}
}

func TestToFindingDefaultsAndValidation(t *testing.T) {
	skill := Skill{ID: "performance", Category: model.CategoryPerformance}
	// bad severity → medium; bad category → skill default; empty msg → error
	f, err := (rawFinding{Path: "x.go", Line: 1, Severity: "catastrophic", Category: "nonsense", Message: "m"}).toFinding(skill)
	if err != nil {
		t.Fatal(err)
	}
	if f.Severity != model.SeverityMedium || f.Category != model.CategoryPerformance {
		t.Errorf("defaults wrong: sev=%q cat=%q", f.Severity, f.Category)
	}
	// valid category override
	f, err = (rawFinding{Path: "x.go", Line: 1, Severity: "low", Category: "secrets", Message: "m"}).toFinding(skill)
	if err != nil {
		t.Fatal(err)
	}
	if f.Category != model.CategorySecrets {
		t.Errorf("category override = %q", f.Category)
	}
	if _, err := (rawFinding{Path: "x.go", Line: 1, Severity: "low", Message: "  "}).toFinding(skill); err == nil {
		t.Error("empty message should fail")
	}
	if _, err := (rawFinding{Path: " ", Line: 1, Severity: "low", Message: "m"}).toFinding(skill); err == nil {
		t.Error("empty path should fail")
	}
}

func TestParseFindingsProsePrefix(t *testing.T) {
	// JSON embedded mid-text without fences
	content := "Review complete. {\"findings\":[{\"path\":\"d.go\",\"line\":2,\"severity\":\"info\",\"message\":\"note\"}]} — done."
	fs, err := parseFindings(content)
	if err != nil {
		t.Fatalf("prose-wrapped: %v", err)
	}
	if len(fs) != 1 || fs[0].Path != "d.go" {
		t.Fatalf("findings = %+v", fs)
	}
	_ = strings.TrimSpace // keep import if unused paths change
}
