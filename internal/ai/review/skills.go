// Package review implements the AI review agent: per-perspective skills
// review the PR diff through the internal/ai client and emit normalized
// model.Finding values that feed the same dedup/report pipeline as
// scanner output. The agent is strictly read-only.
//
// Runtime decision (round-02 spike): the agent loop runs in-process on
// internal/ai rather than shelling out to opencode — zero-config Ollama,
// single-binary/container distribution, and mock-server testability. The
// skill/prompt/output-schema layer is runtime-agnostic for a future
// opencode-based interactive review.
package review

import (
	"embed"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Eng-Elias/codetective/internal/model"
)

//go:embed skills/*/SKILL.md
var builtinSkills embed.FS

// Skill is a review persona: system prompt + allowed tools + output
// contract. Loaded from skills/<id>/SKILL.md (frontmatter + body).
type Skill struct {
	ID           string         // "security" | "performance" | "correctness" | "style"
	Name         string         // display name
	Description  string         // one-line summary (used in prompts + --skills help)
	SystemPrompt string         // markdown body — the persona instructions
	Tools        []string       // allowed tool names; empty = all read-only tools
	Category     model.Category // default category for its findings
}

// frontmatter is the YAML block at the top of SKILL.md.
type frontmatter struct {
	Name        string   `yaml:"name"`
	Description string   `yaml:"description"`
	Tools       []string `yaml:"tools"`
	Category    string   `yaml:"category"`
}

// LoadBuiltin reads the embedded skills. Returns them sorted by ID for
// deterministic task ordering.
func LoadBuiltin() ([]Skill, error) {
	entries, err := fs.ReadDir(builtinSkills, "skills")
	if err != nil {
		return nil, err
	}
	var skills []Skill
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		data, err := fs.ReadFile(builtinSkills, path.Join("skills", e.Name(), "SKILL.md"))
		if err != nil {
			return nil, fmt.Errorf("skill %s: %w", e.Name(), err)
		}
		s, err := parseSkill(e.Name(), string(data))
		if err != nil {
			return nil, err
		}
		skills = append(skills, s)
	}
	sort.Slice(skills, func(i, j int) bool { return skills[i].ID < skills[j].ID })
	return skills, nil
}

// parseSkill splits "---\n<yaml>\n---\n<body>" and validates.
func parseSkill(dirName, content string) (Skill, error) {
	body := content
	var fm frontmatter
	if strings.HasPrefix(content, "---\n") {
		rest := content[4:]
		if i := strings.Index(rest, "\n---"); i >= 0 {
			if err := yaml.Unmarshal([]byte(rest[:i]), &fm); err != nil {
				return Skill{}, fmt.Errorf("skill %s: bad frontmatter: %w", dirName, err)
			}
			body = strings.TrimLeft(rest[i+len("\n---"):], "\n")
		}
	}
	s := Skill{
		ID:           firstNonEmpty(fm.Name, dirName),
		Name:         firstNonEmpty(fm.Name, dirName),
		Description:  fm.Description,
		SystemPrompt: strings.TrimSpace(body),
		Tools:        fm.Tools,
		Category:     model.Category(firstNonEmpty(fm.Category, "quality")),
	}
	if s.SystemPrompt == "" {
		return Skill{}, fmt.Errorf("skill %s: empty prompt body", s.ID)
	}
	return s, nil
}

// Select filters skills by comma-separated IDs ("security,performance").
// Empty sel = all skills. Unknown IDs are an error listing valid ones.
func Select(skills []Skill, sel string) ([]Skill, error) {
	if strings.TrimSpace(sel) == "" {
		return skills, nil
	}
	want := map[string]bool{}
	for _, s := range strings.Split(sel, ",") {
		want[strings.ToLower(strings.TrimSpace(s))] = true
	}
	var out []Skill
	var unknown []string
	for _, s := range skills {
		if want[s.ID] {
			out = append(out, s)
			delete(want, s.ID)
		}
	}
	for id := range want {
		unknown = append(unknown, id)
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		var valid []string
		for _, s := range skills {
			valid = append(valid, s.ID)
		}
		return nil, fmt.Errorf("unknown skill(s) %s — available: %s", strings.Join(unknown, ", "), strings.Join(valid, ", "))
	}
	return out, nil
}

func firstNonEmpty(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
