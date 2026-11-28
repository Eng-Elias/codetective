// Package model defines the canonical Finding type all scanners and
// AI agents emit. SARIF is the transport bus; Finding is the domain type.
package model

// Finding is a single normalized code-review finding.
type Finding struct {
	Fingerprint string   `json:"fingerprint"` // fpv1: hash(relpath, line, namespaced rule)
	RuleID      string   `json:"rule_id"`     // scanner-namespaced, e.g. "opengrep:go.lang.security.x"
	Severity    Severity `json:"severity"`
	Category    Category `json:"category"`
	Path        string   `json:"path"` // repo-relative, "/" separators
	Line        int      `json:"line"`
	Message     string   `json:"message"`
	Scanners    []string `json:"scanners"` // provenance, merged on dedup
}

type Severity string

const (
	SeverityCritical Severity = "critical"
	SeverityHigh     Severity = "high"
	SeverityMedium   Severity = "medium"
	SeverityLow      Severity = "low"
	SeverityInfo     Severity = "info"
)

type Category string

const (
	CategorySecurity    Category = "security"
	CategoryDeps        Category = "deps"
	CategorySecrets     Category = "secrets"
	CategoryIaC         Category = "iac"
	CategoryCI          Category = "ci"
	CategoryQuality     Category = "quality"
	CategoryPerformance Category = "performance"
)
