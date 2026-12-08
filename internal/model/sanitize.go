package model

import (
	"regexp"
	"strings"
)

// This file is the output-side trust boundary: everything a scanner or
// LLM agent produced is untrusted text. Before findings reach reports,
// PR comments, SARIF, JSON, or 'codetective fix', secret-shaped values
// are redacted, report sentinel markers are stripped, and control
// characters are removed. The LLM never needs the secret VALUE to judge
// a finding — location and shape are enough.

// reportSentinel is the sticky-comment marker. Finding text containing
// it could corrupt sentinel-based comment updates.
const reportSentinel = "<!-- codetective-report -->"

// MaxTextField caps any single user-facing text field. Generous — real
// messages are a few hundred chars; this only stops pathological output.
const MaxTextField = 8000

// secretValuePatterns match credential material that must never be
// echoed into reports, comments, SARIF, or patches. Ordered roughly by
// confidence: token shapes first, then generic assignments.
var secretValuePatterns = []*regexp.Regexp{
	// PEM private-key blocks (multiline).
	regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`),
	regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
	// Well-known token shapes.
	regexp.MustCompile(`\bsk-(?:ant-|proj-|or-|svcacct-)?[A-Za-z0-9_-]{16,}\b`),
	regexp.MustCompile(`\boc_(?:sk|pk)_[A-Za-z0-9_-]{10,}\b`),
	regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
	regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bASIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`),
	// JWTs (three base64url segments, first starts eyJ).
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`),
	// Generic credential assignments: name = "value" / name: 'value'.
	// Quoted values ≥8 chars, or bare values ≥16 chars — short bare
	// values would mangle ordinary prose.
	regexp.MustCompile(`(?i)(?:api[_-]?key|api[_-]?secret|secret[_-]?key|access[_-]?key|private[_-]?key|client[_-]?secret|password|passwd|pwd|auth[_-]?token|access[_-]?token|refresh[_-]?token|session[_-]?token|bearer[_-]?token|secret|token)\b["']?\s*[:=]\s*"[^"\n]{8,}"`),
	regexp.MustCompile(`(?i)(?:api[_-]?key|api[_-]?secret|secret[_-]?key|access[_-]?key|private[_-]?key|client[_-]?secret|password|passwd|pwd|auth[_-]?token|access[_-]?token|refresh[_-]?token|session[_-]?token|bearer[_-]?token|secret|token)\b["']?\s*[:=]\s*'[^'\n]{8,}'`),
	regexp.MustCompile("(?i)(?:api[_-]?key|api[_-]?secret|secret[_-]?key|access[_-]?key|private[_-]?key|client[_-]?secret|password|passwd|pwd|auth[_-]?token|access[_-]?token|refresh[_-]?token|session[_-]?token|bearer[_-]?token|secret|token)\\b[\"']?\\s*[:=]\\s*[^\\s\"'`,;]{16,}"),
}

// RedactString replaces secret-shaped substrings with "***". It never
// adds or removes lines, so it is safe to run over unified diffs —
// hunk line counts and structure are preserved.
func RedactString(s string) string {
	for _, re := range secretValuePatterns {
		s = re.ReplaceAllString(s, "***")
	}
	return s
}

// HasSecretShape reports whether s contains credential material —
// used by the fix guard to flag patches that would COMMIT a secret.
func HasSecretShape(s string) bool {
	for _, re := range secretValuePatterns {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

// SanitizeText prepares one user-facing string: secrets redacted,
// sentinel stripped, control chars removed, length capped. Exported
// for non-Finding untrusted text (e.g. the triage narrative).
func SanitizeText(s string) string { return sanitizeText(s) }

// sanitizeText prepares one user-facing string: secrets redacted,
// sentinel stripped, control chars removed, length capped.
func sanitizeText(s string) string {
	s = RedactString(s)
	s = strings.ReplaceAll(s, reportSentinel, "")
	// Strip C0/C1 control chars except \n and \t — they can break
	// markdown rendering or smuggle terminal escapes into logs.
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' || r == '\t' {
			b.WriteRune(r)
			continue
		}
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			continue
		}
		b.WriteRune(r)
	}
	s = b.String()
	if len(s) > MaxTextField {
		s = s[:MaxTextField] + "…[truncated]"
	}
	return s
}

// SanitizeFinding scrubs one finding's untrusted text fields in place:
// message, snippet, triage rationale/comment, and the suggested fix's
// summary and diff. Machine fields (paths, rule IDs, fingerprints,
// verdict decisions, audit hashes) are untouched.
func SanitizeFinding(f *Finding) {
	f.Message = sanitizeText(f.Message)
	f.Snippet = sanitizeText(f.Snippet)
	if f.Verdict != nil {
		f.Verdict.Rationale = sanitizeText(f.Verdict.Rationale)
		f.Verdict.SuggestedComment = sanitizeText(f.Verdict.SuggestedComment)
	}
	if f.SuggestedFix != nil {
		f.SuggestedFix.Summary = sanitizeText(f.SuggestedFix.Summary)
		// RedactString preserves line structure — hunk counts stay valid.
		f.SuggestedFix.Diff = RedactString(f.SuggestedFix.Diff)
	}
}

// SanitizeFindings applies SanitizeFinding to every element.
func SanitizeFindings(fs []Finding) {
	for i := range fs {
		SanitizeFinding(&fs[i])
	}
}
