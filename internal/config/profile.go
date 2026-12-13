package config

import (
	"fmt"
	"strings"

	"github.com/Eng-Elias/codetective/internal/model"
)

// ProfileSpec is the resolved effect of a review profile preset.
type ProfileSpec struct {
	Name        string
	Skills      string         // comma-separated skill ids; "" = all
	FailOn      string         // "" = keep config/default
	MinSeverity model.Severity // findings below this are dropped; "" = no floor
}

// profilePresets maps profile names to their spec. Explicit config
// keys and flags always win over the preset.
var profilePresets = map[string]ProfileSpec{
	"chill": {
		Name:        "chill",
		Skills:      "security,performance,correctness", // no style persona
		FailOn:      "high",
		MinSeverity: model.SeverityHigh, // critical+high only
	},
	"balanced": {
		Name: "balanced", // status quo: all skills, config fail_on, all severities
	},
	"strict": {
		Name:   "strict",
		Skills: "",       // all skills incl. style
		FailOn: "medium", // fix-now gate
	},
}

// ResolveProfile returns the spec for c.Profile. Empty profile = balanced.
// Unknown names are an error — a typo should not silently change gating.
func (c *Config) ResolveProfile() (ProfileSpec, error) {
	name := strings.ToLower(strings.TrimSpace(c.Profile))
	if name == "" {
		name = "balanced"
	}
	spec, ok := profilePresets[name]
	if !ok {
		return ProfileSpec{}, fmt.Errorf("profile %q unknown — use chill|balanced|strict", c.Profile)
	}
	return spec, nil
}

// ProfileSkills returns the skill selection a profile implies when the
// --skills flag is empty. "" means all skills.
func (c *Config) ProfileSkills() string {
	spec, err := c.ResolveProfile()
	if err != nil {
		return ""
	}
	return spec.Skills
}

// MinSeverity returns the severity floor imposed by the profile.
// "" means no floor (balanced/strict show everything).
func (c *Config) MinSeverity() model.Severity {
	spec, err := c.ResolveProfile()
	if err != nil {
		return ""
	}
	return spec.MinSeverity
}

// PathSkip reports whether path matches a skip:true path_instruction.
func (c *Config) PathSkip(path string) bool {
	for _, pi := range c.PathInstructions {
		if pi.Skip && matchAny([]string{pi.Path}, path) {
			return true
		}
	}
	return false
}

// PathNotes returns instruction texts for path, in config order.
func (c *Config) PathNotes(path string) []string {
	var out []string
	for _, pi := range c.PathInstructions {
		if pi.Instruction != "" && matchAny([]string{pi.Path}, path) {
			out = append(out, pi.Instruction)
		}
	}
	return out
}

// SkipGlobs returns the globs of skip:true instructions for the AI
// review's diff-section filter.
func (c *Config) SkipGlobs() []string {
	var out []string
	for _, pi := range c.PathInstructions {
		if pi.Skip {
			out = append(out, pi.Path)
		}
	}
	return out
}

// FilterMinSeverity drops findings below the profile's severity floor.
// No-op for balanced/strict or unknown profiles.
func (c *Config) FilterMinSeverity(findings []model.Finding) []model.Finding {
	floor := c.MinSeverity()
	if floor == "" {
		return findings
	}
	out := make([]model.Finding, 0, len(findings))
	for _, f := range findings {
		if model.SeverityRank(f.Severity) >= model.SeverityRank(floor) {
			out = append(out, f)
		}
	}
	return out
}

// ValidateProfileAndInstructions checks profile name and instruction
// entries. Called from scan/fix setup.
func (c *Config) ValidateProfileAndInstructions() error {
	if _, err := c.ResolveProfile(); err != nil {
		return err
	}
	for i, pi := range c.PathInstructions {
		if strings.TrimSpace(pi.Path) == "" {
			return fmt.Errorf("path_instructions[%d]: path (glob) required", i)
		}
		if !pi.Skip && strings.TrimSpace(pi.Instruction) == "" {
			return fmt.Errorf("path_instructions[%d] (%s): set skip: true or an instruction", i, pi.Path)
		}
	}
	return nil
}
