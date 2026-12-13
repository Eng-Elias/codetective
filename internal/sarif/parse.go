package sarif

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/Eng-Elias/codetective/internal/model"
)

// SARIF 2.1.0 shapes — fields needed for normalization.
type document struct {
	Runs []run `json:"runs"`
}
type run struct {
	Tool               tool              `json:"tool"`
	Results            []result          `json:"results"`
	OriginalURIBaseIDs map[string]uriRef `json:"originalUriBaseIds"`
}
type uriRef struct {
	URI string `json:"uri"`
}
type tool struct {
	Driver driver `json:"driver"`
}
type driver struct {
	Name  string `json:"name"`
	Rules []rule `json:"rules"`
}
type rule struct {
	ID                   string                 `json:"id"`
	DefaultConfiguration ruleConfigLevel        `json:"defaultConfiguration"`
	Properties           map[string]interface{} `json:"properties"`
}
type ruleConfigLevel struct {
	Level string `json:"level"`
}
type result struct {
	RuleID    string     `json:"ruleId"`
	RuleIndex int        `json:"ruleIndex"`
	Level     string     `json:"level"`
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
	StartLine int     `json:"startLine"`
	Snippet   snippet `json:"snippet"`
}
type snippet struct {
	Text string `json:"text"`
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
		ruleByID := map[string]rule{}
		ruleByIndex := map[int]string{}
		for i, rl := range r.Tool.Driver.Rules {
			ruleByID[rl.ID] = rl
			ruleByIndex[i] = rl.ID
		}
		for _, res := range r.Results {
			ruleID := res.RuleID
			if ruleID == "" {
				ruleID = ruleByIndex[res.RuleIndex]
			}
			rl := ruleByID[ruleID]
			clean := scannerRuleID(scanner, cleanRuleID(ruleID))
			cat := inferCategory(scanner, rl, res, clean)
			sev := resolveSeverity(res, rl, cat)
			namespaced := scanner + ":" + clean
			// results with no locations are repo-level findings —
			// synthesize a file-level entry rather than silently dropping
			if len(res.Locations) == 0 {
				findings = append(findings, model.Finding{
					RuleIDs:  []string{namespaced},
					Severity: sev,
					Category: cat,
					Path:     "",
					Line:     0,
					Message:  strings.TrimSpace(res.Message.Text),
					Scanners: []string{scanner},
				})
				continue
			}
			for _, loc := range res.Locations {
				reg := loc.Physical.Region
				p := normalizePath(loc.Physical.Artifact.URI, repoRoot, r.OriginalURIBaseIDs)
				if p == "" {
					continue
				}
				snip := strings.TrimSpace(reg.Snippet.Text)
				if cat == model.CategorySecrets && snip != "" {
					snip = redact(snip)
				}
				findings = append(findings, model.Finding{
					RuleIDs:  []string{namespaced},
					Severity: sev,
					Category: cat,
					Path:     p,
					Line:     reg.StartLine,
					Message:  strings.TrimSpace(res.Message.Text),
					Scanners: []string{scanner},
					Snippet:  snip,
				})
			}
		}
	}
	return suppressNosem(findings, repoRoot), nil
}

// redact masks the middle of a secret snippet — findings must never
// leak the credential itself (gitleaks --redact rule, applied here too).
func redact(s string) string {
	if len(s) <= 12 {
		return "…"
	}
	return s[:4] + "…" + s[len(s)-4:]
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
// Careful: never strip the dot of hidden files (.env is a real filename).
func normalizePath(uri, repoRoot string, bases map[string]uriRef) string {
	if uri == "" {
		return ""
	}
	if u, err := url.Parse(uri); err == nil && u.Scheme == "file" {
		uri = u.Path
	}
	uri = strings.ReplaceAll(uri, "\\", "/")

	// trivy: paths are relative to originalUriBaseIds ROOTPATH — resolve
	// absolute forms against the base first
	for _, base := range bases {
		prefix := strings.TrimPrefix(base.URI, "file://")
		if prefix != "" && strings.HasPrefix(uri, prefix) {
			uri = strings.TrimPrefix(uri, prefix)
			break
		}
	}

	for strings.HasPrefix(uri, "./") {
		uri = uri[2:]
	}
	if repoRoot != "" {
		root := strings.ReplaceAll(repoRoot, "\\", "/")
		if strings.HasPrefix(uri, root+"/") {
			return uri[len(root)+1:]
		}
	}
	// still absolute (outside the repo): keep it absolute — stripping
	// the leading slash would fake a repo-relative path
	if strings.HasPrefix(uri, "/") {
		return uri
	}
	return strings.TrimPrefix(uri, "/")
}
