package diff

import "github.com/Eng-Elias/codetective/internal/model"

// FilterFindings keeps findings whose location falls inside the diff
// (expanded by contextLines). Findings in untouched files are dropped.
func FilterFindings(findings []model.Finding, m Map, contextLines int) []model.Finding {
	out := make([]model.Finding, 0, len(findings))
	for _, f := range findings {
		if m.Contains(f.Path, f.Line, contextLines) {
			out = append(out, f)
		}
	}
	return out
}
