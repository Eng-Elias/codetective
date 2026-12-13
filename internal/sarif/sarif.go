// Package sarif reads SARIF 2.1.0 and normalizes it into model.Finding.
// Normalization rules (from research): repo-relative paths, canonical
// severities, scanner-namespaced ruleIds.
package sarif
