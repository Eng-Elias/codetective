package ai

import (
	"regexp"
	"strings"
)

// secretPatterns match well-known token shapes. Used to scrub provider
// error text before it reaches logs — defense in depth, since a
// misbehaving endpoint could echo the credential back.
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\bsk-(?:ant-|proj-|or-|svcacct-)?[A-Za-z0-9_-]{16,}\b`),
	regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
	regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`),
}

// RedactSecrets replaces token-shaped substrings with "***".
func RedactSecrets(s string) string {
	for _, re := range secretPatterns {
		s = re.ReplaceAllString(s, "***")
	}
	return s
}

// redactAll scrubs explicit secret values plus pattern-shaped tokens.
// Short secrets (< 8 chars) are skipped — replacing them would mangle
// ordinary words.
func redactAll(s string, secrets []string) string {
	for _, sec := range secrets {
		if len(sec) >= 8 {
			s = strings.ReplaceAll(s, sec, "***")
		}
	}
	return RedactSecrets(s)
}
