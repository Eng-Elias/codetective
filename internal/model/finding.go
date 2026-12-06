// Package model defines the canonical Finding type all scanners and
// AI agents emit. SARIF is the transport bus; Finding is the domain type.
package model

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strconv"
	"strings"
)

// Finding is a single normalized code-review finding.
type Finding struct {
	Fingerprint string   `json:"fingerprint"` // "fpv1:" + hash — algorithm version embedded
	RuleIDs     []string `json:"rule_ids"`    // scanner-namespaced; grows on dedup merge
	Severity    Severity `json:"severity"`
	Category    Category `json:"category"`
	Path        string   `json:"path"` // repo-relative, "/" separators
	Line        int      `json:"line"`
	Message     string   `json:"message"`
	Scanners    []string `json:"scanners"` // provenance, merged on dedup
	Snippet     string   `json:"snippet,omitempty"`
	// Verdict is the AI triage reviewer's decision (v0.4). nil means the
	// finding was never triaged (triage off, or its batch failed/budget
	// cut) — unreviewed findings stay visible; the AI layer can hide
	// noise but never silently delete a deterministic finding.
	Verdict *Verdict `json:"verdict,omitempty"`
	// SuggestedFix is an AI-proposed unified diff anchored to this
	// finding (v0.4 round 4). Emitted inline by the review/triage
	// agents when confident, gap-filled by internal/ai/fix, applied
	// locally by 'codetective fix'. Always a recommendation — nothing
	// is applied without explicit user action.
	SuggestedFix *Fix `json:"suggested_fix,omitempty"`
}

// Fix is a suggested code change for one finding: a unified diff
// fragment (repo-relative paths) plus a one-line rationale.
type Fix struct {
	Diff    string `json:"diff"`              // unified diff; may cover only part of a file
	Summary string `json:"summary,omitempty"` // what the patch does and why
}

// VerdictDecision is the triage outcome for one finding.
type VerdictDecision string

const (
	// VerdictKeep — real, actionable; shown normally.
	VerdictKeep VerdictDecision = "keep"
	// VerdictDrop — false positive / noise; hidden from report+comment
	// but retained in JSON and the --show-dropped view.
	VerdictDrop VerdictDecision = "drop"
	// VerdictUnsure — low-confidence drop; shown in the "possibly
	// relevant" tier rather than hidden.
	VerdictUnsure VerdictDecision = "unsure"
)

// Verdict records one triage decision plus its audit trail.
type Verdict struct {
	Decision         VerdictDecision `json:"decision"`
	Confidence       float64         `json:"confidence"`                  // 0..1 self-reported
	Rationale        string          `json:"rationale,omitempty"`         // why keep/drop/unsure
	Severity         *Severity       `json:"severity,omitempty"`          // re-scored severity; nil = unchanged
	SuggestedComment string          `json:"suggested_comment,omitempty"` // final user-facing text
	Model            string          `json:"model,omitempty"`             // model that served the verdict
	PromptHash       string          `json:"prompt_hash,omitempty"`       // sha256 of the batch prompt, for audit
}

// Dropped reports whether triage set this finding aside.
func (f Finding) Dropped() bool {
	return f.Verdict != nil && f.Verdict.Decision == VerdictDrop
}

// Unsure reports whether triage marked this "possibly relevant".
func (f Finding) Unsure() bool {
	return f.Verdict != nil && f.Verdict.Decision == VerdictUnsure
}

// Visible reports whether the finding appears in report/comment/SARIF.
// Everything except an explicit drop is visible — including unreviewed.
func (f Finding) Visible() bool { return !f.Dropped() }

// VisibleFindings filters to findings that belong in user-facing
// output. Untriaged findings (Verdict nil) pass through.
func VisibleFindings(in []Finding) []Finding {
	out := make([]Finding, 0, len(in))
	for _, f := range in {
		if f.Visible() {
			out = append(out, f)
		}
	}
	return out
}

// UserMessage is the text shown to users: the triage-composed comment
// when present, else the raw scanner/agent message.
func (f Finding) UserMessage() string {
	if f.Verdict != nil && f.Verdict.SuggestedComment != "" {
		return f.Verdict.SuggestedComment
	}
	return f.Message
}

type Severity string

const (
	SeverityCritical Severity = "critical"
	SeverityHigh     Severity = "high"
	SeverityMedium   Severity = "medium"
	SeverityLow      Severity = "low"
	SeverityInfo     Severity = "info"
	SeverityUnknown  Severity = "unknown"
)

func SeverityRank(s Severity) int {
	switch s {
	case SeverityCritical:
		return 5
	case SeverityHigh:
		return 4
	case SeverityMedium:
		return 3
	case SeverityLow:
		return 2
	case SeverityInfo:
		return 1
	default:
		return 0
	}
}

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

// CategoryForRule infers a category from our own rule-ID shape
// (<lang>.<category>.<name>). Scanner-specific inference (trivy tags,
// CVE shapes) lives in internal/sarif/normalize.go.
func CategoryForRule(ruleID string) Category {
	switch {
	case strings.Contains(ruleID, "security"):
		return CategorySecurity
	case strings.Contains(ruleID, "performance"):
		return CategoryPerformance
	case strings.Contains(ruleID, "secrets"):
		return CategorySecrets
	default:
		return CategoryQuality
	}
}

// mergeByLocation controls whether one line with several rules is ONE
// issue. From the research: several SAST/secret rules firing on one
// line are the same underlying issue; different CVEs / IaC checks on
// one line are genuinely different findings with different fixes.
func mergeByLocation(c Category) bool {
	switch c {
	case CategorySecurity, CategorySecrets, CategoryQuality, CategoryPerformance:
		return true
	default: // deps, iac, ci keep rule granularity
		return false
	}
}

// Dedupe collapses findings category-aware and returns them sorted
// deterministically (severity desc → path → line). Fingerprints are
// assigned after merging so they reflect the final finding.
func Dedupe(in []Finding) []Finding {
	type key struct {
		path     string
		line     int
		category Category
		rules    string // empty for location-merged categories
	}
	merged := map[key]*Finding{}
	var order []key
	for _, f := range in {
		k := key{path: f.Path, line: f.Line, category: f.Category}
		if !mergeByLocation(f.Category) {
			rs := append([]string(nil), f.RuleIDs...)
			sort.Strings(rs)
			k.rules = strings.Join(rs, "|")
		}
		cur, ok := merged[k]
		if !ok {
			cp := f
			merged[k] = &cp
			order = append(order, k)
			continue
		}
		cur.merge(f)
	}
	out := make([]Finding, 0, len(merged))
	for _, k := range order {
		f := merged[k]
		f.Fingerprint = fingerprint(*f)
		out = append(out, *f)
	}
	Sort(out)
	return out
}

func (f *Finding) merge(other Finding) {
	for _, s := range other.Scanners {
		if !contains(f.Scanners, s) {
			f.Scanners = append(f.Scanners, s)
		}
	}
	sort.Strings(f.Scanners)
	for _, r := range other.RuleIDs {
		if !contains(f.RuleIDs, r) {
			f.RuleIDs = append(f.RuleIDs, r)
		}
	}
	if SeverityRank(other.Severity) > SeverityRank(f.Severity) {
		f.Severity = other.Severity
	}
	if f.Message == "" {
		f.Message = other.Message
	}
	if f.Snippet == "" {
		f.Snippet = other.Snippet
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// fingerprint is fpv1: mirrors the dedup key — NOT the tool-provided
// fingerprint (gitleaks' is commit-based, unstable for us).
// Location-merged categories hash (category|path|line); rule-granular
// categories also include sorted rule IDs, so two different CVEs or IaC
// checks on one line don't collide. Version is embedded so a future
// fpv2 migration is detectable.
func fingerprint(f Finding) string {
	material := string(f.Category) + "|" + f.Path + "|" + strconv.Itoa(f.Line)
	if !mergeByLocation(f.Category) {
		rs := append([]string(nil), f.RuleIDs...)
		sort.Strings(rs)
		material += "|" + strings.Join(rs, ",")
	}
	h := sha256.Sum256([]byte(material))
	return "fpv1:" + hex.EncodeToString(h[:])[:16]
}

// Sort orders findings deterministically: severity desc → path → line.
// Reports and PR-comment diffs must be stable across runs.
func Sort(fs []Finding) {
	sort.SliceStable(fs, func(i, j int) bool {
		ri, rj := SeverityRank(fs[i].Severity), SeverityRank(fs[j].Severity)
		if ri != rj {
			return ri > rj
		}
		if fs[i].Path != fs[j].Path {
			return fs[i].Path < fs[j].Path
		}
		return fs[i].Line < fs[j].Line
	})
}
