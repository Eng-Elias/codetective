package report

import (
	"strings"
	"testing"

	"github.com/Eng-Elias/codetective/internal/model"
)

func vf(path string, line int, sev model.Severity, cat model.Category, msg string, v *model.Verdict) model.Finding {
	return model.Finding{
		Severity: sev, Category: cat, Path: path, Line: line,
		Message: msg, Scanners: []string{"test"}, Verdict: v,
	}
}

func keepV() *model.Verdict {
	return &model.Verdict{Decision: model.VerdictKeep, Confidence: 0.9, SuggestedComment: "composed: fix the injection"}
}
func dropV() *model.Verdict {
	return &model.Verdict{Decision: model.VerdictDrop, Confidence: 0.9, Rationale: "false positive"}
}
func unsureV() *model.Verdict {
	return &model.Verdict{Decision: model.VerdictUnsure, Confidence: 0.4, Rationale: "maybe"}
}

func TestMarkdownNoFindings(t *testing.T) {
	out := Markdown(nil, Meta{})
	if !strings.Contains(out, "No findings") {
		t.Errorf("empty report = %q", out)
	}
}

func TestMarkdownAllDropped(t *testing.T) {
	findings := []model.Finding{
		vf("a.go", 1, model.SeverityHigh, model.CategorySecurity, "fp1", dropV()),
		vf("b.go", 2, model.SeverityMedium, model.CategoryQuality, "fp2", dropV()),
	}
	out := Markdown(findings, Meta{})
	if !strings.Contains(out, "No actionable findings") {
		t.Errorf("all-dropped should say no actionable findings:\n%s", out)
	}
	if strings.Contains(out, "fp1") || strings.Contains(out, "fp2") {
		t.Error("dropped findings leaked into default report")
	}
	if !strings.Contains(out, "set aside by AI review") {
		t.Error("header should mention set-aside count")
	}
}

func TestMarkdownShowDropped(t *testing.T) {
	findings := []model.Finding{
		vf("a.go", 1, model.SeverityHigh, model.CategorySecurity, "real issue", keepV()),
		vf("b.go", 2, model.SeverityLow, model.CategoryQuality, "noise", dropV()),
	}
	out := Markdown(findings, Meta{ShowDropped: true})
	if !strings.Contains(out, "Set aside by AI review") {
		t.Error("show-dropped section missing")
	}
	if !strings.Contains(out, "false positive") {
		t.Error("dropped rationale missing")
	}
	// composed comment replaces raw message in display (raw stays in JSON)
	if !strings.Contains(out, "composed: fix the injection") {
		t.Error("suggested comment should be displayed")
	}
	if strings.Contains(out, "real issue") {
		t.Error("raw message should be replaced by composed comment")
	}
}

func TestMarkdownUnsureTier(t *testing.T) {
	findings := []model.Finding{
		vf("a.go", 1, model.SeverityHigh, model.CategorySecurity, "real", keepV()),
		vf("b.go", 2, model.SeverityLow, model.CategoryQuality, "maybe", unsureV()),
	}
	out := Markdown(findings, Meta{})
	if !strings.Contains(out, "Possibly relevant") {
		t.Error("unsure tier missing")
	}
	// unsure finding should NOT appear inside its category section count
	if strings.Contains(out, "Quality (1)") {
		t.Error("unsure should not inflate category section")
	}
}

func TestMarkdownNarrative(t *testing.T) {
	out := Markdown([]model.Finding{vf("a.go", 1, model.SeverityHigh, model.CategorySecurity, "x", nil)}, Meta{Narrative: "One SQLi needs fixing."})
	if !strings.Contains(out, "What matters") || !strings.Contains(out, "One SQLi needs fixing.") {
		t.Errorf("narrative missing:\n%s", out)
	}
}

func TestMarkdownUntriagedUnaffected(t *testing.T) {
	// no verdicts → identical shape to pre-triage output
	out := Markdown([]model.Finding{vf("a.go", 1, model.SeverityHigh, model.CategorySecurity, "plain finding", nil)}, Meta{})
	if !strings.Contains(out, "plain finding") || strings.Contains(out, "set aside") {
		t.Errorf("untriaged report changed:\n%s", out)
	}
}
