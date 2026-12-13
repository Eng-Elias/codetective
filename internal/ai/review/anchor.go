package review

import (
	"github.com/Eng-Elias/codetective/internal/diff"
	"github.com/Eng-Elias/codetective/internal/model"
)

// AnchorStats counts what line-anchoring did to a batch of findings.
type AnchorStats struct {
	Kept      int // already on a diff line
	Snapped   int // moved to the nearest diff line within tolerance
	FileLevel int // line reset to 0 — kept as file-level (summary) finding
	Dropped   int // file not in the diff at all — hallucinated path
}

// Anchor validates each finding's line against the added-line ranges of
// the diff. Findings are a recommendation layer, so nothing is silently
// deleted: out-of-range lines snap to the nearest diff line (within
// tolerance) or drop to file-level, and only paths the diff never
// touched are dropped entirely.
func Anchor(findings []model.Finding, m diff.Map, tolerance int) ([]model.Finding, AnchorStats) {
	if tolerance < 0 {
		tolerance = 0
	}
	var stats AnchorStats
	out := make([]model.Finding, 0, len(findings))
	for _, f := range findings {
		ranges, ok := m[f.Path]
		if !ok {
			// Renames alias old→new already in diff.Map; nothing else
			// to try — a path outside the diff is a hallucination.
			stats.Dropped++
			continue
		}
		if f.Line <= 0 {
			out = append(out, f)
			stats.Kept++
			continue
		}
		if inRanges(ranges, f.Line) {
			out = append(out, f)
			stats.Kept++
			continue
		}
		if nearest, dist := nearestLine(ranges, f.Line); dist <= tolerance {
			f.Line = nearest
			out = append(out, f)
			stats.Snapped++
			continue
		}
		// Beyond tolerance: keep the finding but move it to file level
		// so it lands in the summary instead of an inline annotation.
		f.Line = 0
		out = append(out, f)
		stats.FileLevel++
	}
	return out, stats
}

func inRanges(ranges []diff.LineRange, line int) bool {
	for _, r := range ranges {
		if line >= r.Start && line <= r.End {
			return true
		}
	}
	return false
}

// nearestLine returns the closest line covered by any range and its
// distance. Ties prefer the earlier line.
func nearestLine(ranges []diff.LineRange, line int) (int, int) {
	best, bestDist := 0, int(^uint(0)>>1)
	for _, r := range ranges {
		for _, cand := range []int{r.Start, r.End} {
			d := cand - line
			if d < 0 {
				d = -d
			}
			if d < bestDist || (d == bestDist && cand < best) {
				best, bestDist = cand, d
			}
		}
	}
	return best, bestDist
}
