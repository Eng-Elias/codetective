package report

import (
	"github.com/Eng-Elias/codetective/internal/model"
)

// SARIF re-emits normalized findings as a single-run SARIF document —
// forward-looking for v0.3 code-scanning upload. Shape is intentionally
// minimal but schema-valid.

type sarifDoc struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool    sarifTool     `json:"tool"`
	Results []sarifResult `json:"results"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name           string           `json:"name"`
	Version        string           `json:"version"`
	InformationURI string           `json:"informationUri"`
	Rules          []sarifRule      `json:"rules"`
	Properties     sarifDriverProps `json:"properties,omitempty"`
}

// sarifDriverProps carries codetective-specific driver metadata —
// ruleset_version pins the bundled ruleset for reproducibility/support.
type sarifDriverProps struct {
	RulesetVersion string `json:"ruleset_version,omitempty"`
}

type sarifRule struct {
	ID               string         `json:"id"`
	ShortDescription sarifText      `json:"shortDescription"`
	DefaultConfig    sarifDefConfig `json:"defaultConfiguration"`
	Properties       sarifRuleProps `json:"properties"`
}

type sarifText struct {
	Text string `json:"text"`
}

type sarifDefConfig struct {
	Level string `json:"level"`
}

type sarifRuleProps struct {
	Category string `json:"category"`
}

type sarifResult struct {
	RuleID    string          `json:"ruleId"`
	Level     string          `json:"level"`
	Message   sarifText       `json:"message"`
	Locations []sarifLocation `json:"locations"`
	Props     sarifResProps   `json:"properties"`
}

type sarifLocation struct {
	PhysicalLocation sarifPhysLoc `json:"physicalLocation"`
}

type sarifPhysLoc struct {
	ArtifactLocation sarifArtifact `json:"artifactLocation"`
	Region           sarifRegion   `json:"region"`
}

type sarifArtifact struct {
	URI string `json:"uri"`
}

type sarifRegion struct {
	StartLine int `json:"startLine"`
}

type sarifResProps struct {
	Fingerprint string   `json:"fingerprint"`
	Category    string   `json:"category"`
	Scanners    []string `json:"scanners"`
}

// SARIFDocument builds the normalized SARIF document. Findings must be
// pre-sorted (model.Dedupe already does this) for deterministic output.
func SARIFDocument(findings []model.Finding, version, rulesetVersion string) sarifDoc {
	rules := map[string]bool{}
	var ruleList []sarifRule
	var results []sarifResult

	for _, f := range findings {
		ruleID := ""
		if len(f.RuleIDs) > 0 {
			ruleID = f.RuleIDs[0]
		}
		if ruleID == "" {
			ruleID = "codetective:unknown"
		}
		if !rules[ruleID] {
			rules[ruleID] = true
			ruleList = append(ruleList, sarifRule{
				ID:               ruleID,
				ShortDescription: sarifText{Text: ruleID},
				DefaultConfig:    sarifDefConfig{Level: sarifLevel(f.Severity)},
				Properties:       sarifRuleProps{Category: string(f.Category)},
			})
		}
		line := f.Line
		if line < 1 {
			line = 1
		}
		results = append(results, sarifResult{
			RuleID:  ruleID,
			Level:   sarifLevel(f.Severity),
			Message: sarifText{Text: f.Message},
			Locations: []sarifLocation{{
				PhysicalLocation: sarifPhysLoc{
					ArtifactLocation: sarifArtifact{URI: f.Path},
					Region:           sarifRegion{StartLine: line},
				},
			}},
			Props: sarifResProps{
				Fingerprint: f.Fingerprint,
				Category:    string(f.Category),
				Scanners:    f.Scanners,
			},
		})
	}
	if results == nil {
		results = []sarifResult{}
	}
	if ruleList == nil {
		ruleList = []sarifRule{}
	}
	return sarifDoc{
		Schema:  "https://json.schemastore.org/sarif-2.1.0.json",
		Version: "2.1.0",
		Runs: []sarifRun{{
			Tool: sarifTool{Driver: sarifDriver{
				Name:           "codetective",
				Version:        version,
				InformationURI: "https://github.com/Eng-Elias/codetective",
				Rules:          ruleList,
				Properties:     sarifDriverProps{RulesetVersion: rulesetVersion},
			}},
			Results: results,
		}},
	}
}

func sarifLevel(s model.Severity) string {
	switch s {
	case model.SeverityCritical, model.SeverityHigh:
		return "error"
	case model.SeverityMedium:
		return "warning"
	case model.SeverityLow:
		return "note"
	default:
		return "none"
	}
}
