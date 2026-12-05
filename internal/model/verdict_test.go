package model

import "testing"

func TestVerdictVisibility(t *testing.T) {
	base := Finding{Path: "a.go", Line: 1, Severity: SeverityHigh, Category: CategorySecurity}

	// unreviewed → visible
	if !base.Visible() || base.Dropped() || base.Unsure() {
		t.Error("unreviewed finding should be visible, not dropped/unsure")
	}

	keep := base
	keep.Verdict = &Verdict{Decision: VerdictKeep, Confidence: 0.9}
	if !keep.Visible() {
		t.Error("keep should be visible")
	}

	drop := base
	drop.Verdict = &Verdict{Decision: VerdictDrop, Confidence: 0.9}
	if drop.Visible() || !drop.Dropped() {
		t.Error("drop should be hidden")
	}

	unsure := base
	unsure.Verdict = &Verdict{Decision: VerdictUnsure, Confidence: 0.4}
	if !unsure.Visible() || !unsure.Unsure() {
		t.Error("unsure should be visible in possibly-relevant tier")
	}
}

func TestVisibleFindings(t *testing.T) {
	in := []Finding{
		{Path: "a", Line: 1}, // unreviewed
		{Path: "b", Line: 1, Verdict: &Verdict{Decision: VerdictKeep}},
		{Path: "c", Line: 1, Verdict: &Verdict{Decision: VerdictDrop}},
		{Path: "d", Line: 1, Verdict: &Verdict{Decision: VerdictUnsure}},
	}
	out := VisibleFindings(in)
	if len(out) != 3 {
		t.Fatalf("visible = %d, want 3", len(out))
	}
	for _, f := range out {
		if f.Path == "c" {
			t.Error("dropped finding leaked into visible set")
		}
	}
}

func TestUserMessage(t *testing.T) {
	f := Finding{Message: "raw scanner text"}
	if f.UserMessage() != "raw scanner text" {
		t.Errorf("UserMessage = %q", f.UserMessage())
	}
	f.Verdict = &Verdict{Decision: VerdictKeep, SuggestedComment: "composed comment"}
	if f.UserMessage() != "composed comment" {
		t.Errorf("UserMessage with verdict = %q", f.UserMessage())
	}
	// verdict without comment → raw message
	f.Verdict.SuggestedComment = ""
	if f.UserMessage() != "raw scanner text" {
		t.Errorf("UserMessage fallback = %q", f.UserMessage())
	}
}
