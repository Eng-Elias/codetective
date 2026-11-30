package sarif

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/Eng-Elias/codetective/internal/model"
)

// Minimal SARIF 2.1.0 shapes — only what normalization needs.
type document struct {
	Runs []run `json:"runs"`
}
type run struct {
	Tool    tool     `json:"tool"`
	Results []result `json:"results"`
}
type tool struct {
	Driver driver `json:"driver"`
}
type driver struct {
	Name  string `json:"name"`
	Rules []rule `json:"rules"`
}
type rule struct {
	ID                   string          `json:"id"`
	DefaultConfiguration ruleConfigLevel `json:"defaultConfiguration"`
}
type ruleConfigLevel struct {
	Level string `json:"level"`
}
type result struct {
	RuleID    string     `json:"ruleId"`
	RuleIndex int        `json:"ruleIndex"`
	Level     string     `json:"level"` // error|warning|note|none
	Message   message    `json:"message"`
	Locations []location `json:"locations"`
}
type message struct {
	Text string `json:"text"`
}
type location struct {
	Physical physicalLocation `json:"physicalLocation"`
}
type physicalLocation struct {
	Artifact artifact `json:"artifactLocation"`
	Region   region   `json:"region"`
}
type artifact struct {
	URI string `json:"uri"`
}
type region struct {
	StartLine int `json:"startLine"`
}

// ParseFile reads a SARIF file and normalizes results into Findings.
// scanner names the producing scanner (becomes the ruleId namespace);
// repoRoot is stripped from artifact paths.
func ParseFile(path, scanner, repoRoot string) ([]model.Finding, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data, scanner, repoRoot)
}

// Parse normalizes SARIF bytes into Findings.
func Parse(data []byte, scanner, repoRoot string) ([]model.Finding, error) {
	var doc document
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("sarif parse: %w", err)
	}
	var findings []model.Finding
	for _, r := range doc.Runs {
		// results often omit level; severity then comes from the rule's
		// defaultConfiguration (this is how opengrep emits it)
		ruleLevel := map[string]string{}
		ruleByIndex := map[int]string{}
		for i, rl := range r.Tool.Driver.Rules {
			ruleLevel[rl.ID] = rl.DefaultConfiguration.Level
			ruleByIndex[i] = rl.ID
		}
		for _, res := range r.Results {
			ruleID := res.RuleID
			if ruleID == "" {
				ruleID = ruleByIndex[res.RuleIndex]
			}
			level := res.Level
			if level == "" {
				level = ruleLevel[ruleID]
			}
			clean := cleanRuleID(ruleID)
			for _, loc := range res.Locations {
				p := normalizePath(loc.Physical.Artifact.URI, repoRoot)
				if p == "" {
					continue
				}
				findings = append(findings, model.Finding{
					RuleID:   scanner + ":" + clean,
					Severity: mapLevel(level),
					Category: model.CategoryForRule(clean),
					Path:     p,
					Line:     loc.Physical.Region.StartLine,
					Message:  strings.TrimSpace(res.Message.Text),
					Scanners: []string{scanner},
				})
			}
		}
	}
	return findings, nil
}

// cleanRuleID strips opengrep's path-derived namespace prefix. The
// prefix depends on how --config was passed ("rules.python.python.x"
// or "<abs path segments>.python.x"), so we cut everything before the
// first <lang>.<category> pair — our rules always end in that shape.
func cleanRuleID(id string) string {
	id = strings.TrimPrefix(id, "rules.")
	segs := strings.Split(id, ".")
	for i := 0; i+1 < len(segs); i++ {
		if knownLangs[segs[i]] && knownCategories[segs[i+1]] {
			return strings.Join(segs[i:], ".")
		}
	}
	return id
}

var knownLangs = map[string]bool{
	"python": true, "javascript": true, "typescript": true, "go": true,
	"java": true, "ruby": true, "c": true, "cpp": true, "csharp": true,
	"php": true, "rust": true, "kotlin": true, "scala": true, "swift": true,
}

var knownCategories = map[string]bool{
	"security": true, "performance": true, "correctness": true, "style": true,
}

// normalizePath produces repo-relative, forward-slash paths.
func normalizePath(uri, repoRoot string) string {
	if uri == "" {
		return ""
	}
	if u, err := url.Parse(uri); err == nil && u.Scheme == "file" {
		uri = u.Path
	}
	uri = strings.TrimPrefix(uri, "file://")
	uri = strings.ReplaceAll(uri, "\\", "/")
	for strings.HasPrefix(uri, "./") {
		uri = uri[2:]
	}
	if repoRoot != "" {
		root := strings.ReplaceAll(repoRoot, "\\", "/")
		if strings.HasPrefix(uri, root+"/") {
			uri = uri[len(root)+1:]
		}
	}
	return uri
}

// mapLevel maps SARIF levels onto canonical severities.
// Full severity table (incl. per-scanner overrides) lands in round 4.
func mapLevel(level string) model.Severity {
	switch level {
	case "error":
		return model.SeverityHigh
	case "warning":
		return model.SeverityMedium
	case "note":
		return model.SeverityLow
	default:
		return model.SeverityInfo
	}
}
