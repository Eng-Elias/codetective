package review

import (
	"testing"

	"github.com/Eng-Elias/codetective/internal/diff"
	"github.com/Eng-Elias/codetective/internal/model"
)

func TestAnchor(t *testing.T) {
	m := diff.Map{
		"a.go": {{Start: 10, End: 12}, {Start: 30, End: 35}},
		"b.go": {{Start: 5, End: 5}},
	}
	findings := []model.Finding{
		{Path: "a.go", Line: 11, Severity: model.SeverityHigh},    // in range → kept
		{Path: "a.go", Line: 14, Severity: model.SeverityLow},     // 2 from range end → snap (tol 3)
		{Path: "a.go", Line: 40, Severity: model.SeverityLow},     // 5 from nearest → file-level
		{Path: "a.go", Line: 0, Severity: model.SeverityInfo},     // file-level already → kept
		{Path: "ghost.go", Line: 3, Severity: model.SeverityHigh}, // not in diff → dropped
		{Path: "b.go", Line: 100, Severity: model.SeverityMedium}, // far → file-level
	}
	out, stats := Anchor(findings, m, 3)

	if stats.Kept != 2 || stats.Snapped != 1 || stats.FileLevel != 2 || stats.Dropped != 1 {
		t.Fatalf("stats = %+v", stats)
	}
	if len(out) != 5 {
		t.Fatalf("out = %d findings, want 5 (1 dropped)", len(out))
	}
	// snapped finding (was line 14) now sits on line 12; the far one (was
	// line 40) dropped to file-level. Both are SeverityLow on a.go.
	var lows []int
	for _, f := range out {
		if f.Path == "a.go" && f.Severity == model.SeverityLow {
			lows = append(lows, f.Line)
		}
		if f.Path == "ghost.go" {
			t.Error("ghost path should be dropped")
		}
	}
	if len(lows) != 2 || lows[0] != 12 || lows[1] != 0 {
		t.Errorf("a.go low-severity lines = %v, want [12 0]", lows)
	}
}

func TestAnchorZeroTolerance(t *testing.T) {
	m := diff.Map{"a.go": {{Start: 10, End: 12}}}
	fs := []model.Finding{{Path: "a.go", Line: 13}}
	out, stats := Anchor(fs, m, 0)
	// 13 is 1 away, tolerance 0 → file-level
	if stats.Snapped != 0 || stats.FileLevel != 1 || out[0].Line != 0 {
		t.Fatalf("tol=0: stats=%+v out=%+v", stats, out)
	}
}

func TestAnchorNilMap(t *testing.T) {
	fs := []model.Finding{{Path: "a.go", Line: 1}}
	out, stats := Anchor(fs, nil, 3)
	if len(out) != 0 || stats.Dropped != 1 {
		t.Fatalf("nil map should drop all: out=%v stats=%+v", out, stats)
	}
}
