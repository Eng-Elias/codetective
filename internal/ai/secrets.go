package ai

import (
	"strings"

	"github.com/Eng-Elias/codetective/internal/model"
)

// RedactSecrets replaces secret-shaped substrings with "***". The
// pattern set lives in internal/model so findings, verdicts, patches,
// and provider error text all share one definition of "secret-shaped".
func RedactSecrets(s string) string {
	return model.RedactString(s)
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
