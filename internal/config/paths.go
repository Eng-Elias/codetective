package config

import (
	"github.com/bmatcuk/doublestar/v4"

	"github.com/Eng-Elias/codetective/internal/model"
)

// FilterPaths applies paths.include/exclude to findings.
// Include empty = everything included; exclude always applies.
func (c *Config) FilterPaths(findings []model.Finding) []model.Finding {
	if len(c.Paths.Include) == 0 && len(c.Paths.Exclude) == 0 {
		return findings
	}
	out := make([]model.Finding, 0, len(findings))
	for _, f := range findings {
		if len(c.Paths.Include) > 0 && !matchAny(c.Paths.Include, f.Path) {
			continue
		}
		if matchAny(c.Paths.Exclude, f.Path) {
			continue
		}
		out = append(out, f)
	}
	return out
}

func matchAny(patterns []string, path string) bool {
	for _, p := range patterns {
		if ok, err := doublestar.Match(p, path); err == nil && ok {
			return true
		}
	}
	return false
}
