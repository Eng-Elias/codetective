package sarif

import (
	"strconv"
	"strings"

	"github.com/Eng-Elias/codetective/internal/model"
)

// Severity resolution chain (verified empirically per scanner, see
// research/scanhub-prototype/merge_sarif.py):
//  1. rule.properties["security-severity"] as CVSS  — trivy
//  2. uppercase severity in rule.properties.tags    — trivy
//  3. result.level                                  — zizmor, checkov
//  4. rule.defaultConfiguration.level               — opengrep
//  5. fallback: secrets default critical, else info
func resolveSeverity(res result, rl rule, category model.Category) model.Severity {
	if rl.Properties != nil {
		if cvss, ok := rl.Properties["security-severity"]; ok {
			if s := severityFromCVSS(cvss); s != "" {
				return s
			}
		}
		if tags, ok := rl.Properties["tags"].([]any); ok {
			for _, t := range tags {
				if ts, ok := t.(string); ok {
					switch strings.ToUpper(ts) {
					case "CRITICAL":
						return model.SeverityCritical
					case "HIGH":
						return model.SeverityHigh
					case "MEDIUM":
						return model.SeverityMedium
					case "LOW":
						return model.SeverityLow
					}
				}
			}
		}
	}
	if s := levelToSeverity(res.Level); s != "" {
		return s
	}
	if s := levelToSeverity(rl.DefaultConfiguration.Level); s != "" {
		return s
	}
	if category == model.CategorySecrets {
		return model.SeverityCritical // secrets have no level — worst-case default
	}
	return model.SeverityInfo
}

// severityFromCVSS: GitHub's banding.
func severityFromCVSS(v any) model.Severity {
	var f float64
	switch x := v.(type) {
	case float64:
		f = x
	case string:
		var err error
		f, err = strconv.ParseFloat(x, 64)
		if err != nil {
			return ""
		}
	default:
		return ""
	}
	switch {
	case f >= 9.0:
		return model.SeverityCritical
	case f >= 7.0:
		return model.SeverityHigh
	case f >= 4.0:
		return model.SeverityMedium
	case f > 0:
		return model.SeverityLow
	}
	return ""
}

func levelToSeverity(level string) model.Severity {
	switch strings.ToLower(level) {
	case "error":
		return model.SeverityHigh
	case "warning":
		return model.SeverityMedium
	case "note":
		return model.SeverityLow
	case "none":
		return model.SeverityInfo
	// some tools put canonical severities straight in level
	case "critical":
		return model.SeverityCritical
	case "high":
		return model.SeverityHigh
	case "medium":
		return model.SeverityMedium
	case "low":
		return model.SeverityLow
	}
	return ""
}

// inferCategory: SARIF carries no category field. Priority:
//  1. rule tags (trivy: vulnerability|misconfiguration|secret)
//  2. scanner-specific shapes (zizmor → ci; CVE/GHSA → deps; DS-/AWS-/AKS- → iac)
//  3. our ruleset ids (<lang>.security.x etc.)
func inferCategory(scanner string, rl rule, res result, cleanRuleID string) model.Category {
	if rl.Properties != nil {
		if tags, ok := rl.Properties["tags"].([]any); ok {
			for _, t := range tags {
				if ts, ok := t.(string); ok {
					switch strings.ToLower(ts) {
					case "vulnerability", "dependency":
						return model.CategoryDeps
					case "misconfiguration":
						return model.CategoryIaC
					case "secret", "exposure":
						return model.CategorySecrets
					}
				}
			}
		}
	}
	if scanner == "zizmor" {
		return model.CategoryCI
	}
	lower := strings.ToLower(cleanRuleID)
	switch {
	case strings.HasPrefix(lower, "cve-"), strings.HasPrefix(lower, "ghsa-"):
		return model.CategoryDeps
	case strings.HasPrefix(lower, "ds-"), strings.HasPrefix(lower, "aws-"), strings.HasPrefix(lower, "aks-"):
		return model.CategoryIaC
	case strings.HasPrefix(lower, "generic.secrets."):
		return model.CategorySecrets
	}
	return model.CategoryForRule(cleanRuleID)
}

// scannerRuleID applies scanner-specific ID cleanup:
// zizmor emits "zizmor/<audit>" — strip the redundant prefix.
func scannerRuleID(scanner, id string) string {
	if scanner == "zizmor" {
		id = strings.TrimPrefix(id, "zizmor/")
	}
	return id
}
