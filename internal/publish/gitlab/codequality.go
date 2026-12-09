package gitlab

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/Eng-Elias/codetective/internal/model"
	"github.com/Eng-Elias/codetective/internal/publish"
)

// CodeQualityFileName is the conventional artifact name GitLab's
// code-quality report widget picks up via
// `artifacts:reports:codequality`.
const CodeQualityFileName = "gl-code-quality-report.json"

// codeQualityIssue is one entry in the GitLab code-quality report.
// The format is a JSON array of CodeClimate-style objects; GitLab
// requires description, fingerprint, severity, and location.
type codeQualityIssue struct {
	Description   string              `json:"description"`
	CheckName     string              `json:"check_name"`
	Fingerprint   string              `json:"fingerprint"`
	Severity      string              `json:"severity"`
	EngineName    string              `json:"engine_name"`
	EngineVersion string              `json:"engine_version"`
	Type          string              `json:"type"`
	Categories    []string            `json:"categories,omitempty"`
	Location      codeQualityLocation `json:"location"`
}

type codeQualityLocation struct {
	Path  string           `json:"path"`
	Lines codeQualityLines `json:"lines"`
}

type codeQualityLines struct {
	Begin int `json:"begin"`
}

// gitlabSeverity maps codetective severities onto GitLab's scale
// (blocker > critical > major > minor > info). Our five levels map
// 1:1 onto theirs, preserving order.
func gitlabSeverity(s model.Severity) string {
	switch s {
	case model.SeverityCritical:
		return "blocker"
	case model.SeverityHigh:
		return "critical"
	case model.SeverityMedium:
		return "major"
	case model.SeverityLow:
		return "minor"
	case model.SeverityInfo:
		return "info"
	}
	return "major"
}

// WriteCodeQualityReport renders findings as a GitLab code-quality
// report (a single JSON array, no BOM) at path. An empty finding set
// still writes `[]` so the widget can diff against previous runs.
func WriteCodeQualityReport(findings []model.Finding, path, version string) error {
	issues := make([]codeQualityIssue, 0, len(findings))
	for _, f := range findings {
		if f.Path == "" {
			continue
		}
		line := f.Line
		if line < 1 {
			line = 1
		}
		checkName := "codetective"
		if len(f.RuleIDs) > 0 {
			checkName = f.RuleIDs[0]
		} else if len(f.Scanners) > 0 {
			checkName = f.Scanners[0]
		}
		issue := codeQualityIssue{
			Description:   f.UserMessage(),
			CheckName:     checkName,
			Fingerprint:   f.Fingerprint,
			Severity:      gitlabSeverity(f.Severity),
			EngineName:    "codetective",
			EngineVersion: publish.FirstNonEmpty(version, "dev"),
			Type:          "issue",
			Location: codeQualityLocation{
				Path:  strings.TrimPrefix(f.Path, "./"),
				Lines: codeQualityLines{Begin: line},
			},
		}
		if f.Category != "" {
			issue.Categories = []string{string(f.Category)}
		}
		issues = append(issues, issue)
	}
	data, err := json.Marshal(issues)
	if err != nil {
		return err
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}
