package review

import (
	"strings"
	"testing"

	"github.com/Eng-Elias/codetective/internal/model"
)

func TestLoadBuiltin(t *testing.T) {
	skills, err := LoadBuiltin()
	if err != nil {
		t.Fatalf("LoadBuiltin: %v", err)
	}
	want := []string{"correctness", "performance", "security", "style"}
	if len(skills) != len(want) {
		t.Fatalf("got %d skills, want %d", len(skills), len(want))
	}
	for i, s := range skills {
		if s.ID != want[i] {
			t.Errorf("skill[%d].ID = %q, want %q (sorted)", i, s.ID, want[i])
		}
		if s.SystemPrompt == "" {
			t.Errorf("skill %s: empty system prompt", s.ID)
		}
		if s.Description == "" {
			t.Errorf("skill %s: empty description", s.ID)
		}
	}
	// Category sanity: security skill must default to security category.
	for _, s := range skills {
		if s.ID == "security" && s.Category != model.CategorySecurity {
			t.Errorf("security skill category = %q", s.Category)
		}
	}
}

func TestSelect(t *testing.T) {
	skills, err := LoadBuiltin()
	if err != nil {
		t.Fatal(err)
	}
	// empty = all
	all, err := Select(skills, "")
	if err != nil || len(all) != len(skills) {
		t.Fatalf("Select(\"\") = %d skills, err %v", len(all), err)
	}
	// subset, order follows builtin order not selection order
	sub, err := Select(skills, "performance, security")
	if err != nil {
		t.Fatal(err)
	}
	if len(sub) != 2 || sub[0].ID != "performance" || sub[1].ID != "security" {
		t.Fatalf("Select subset = %v", []string{sub[0].ID, sub[1].ID})
	}
	// unknown → error listing valid
	_, err = Select(skills, "security,bogus")
	if err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Fatalf("Select unknown: err = %v", err)
	}
}

func TestParseSkill(t *testing.T) {
	content := `---
name: test-skill
description: a test
tools: [read_file]
category: security
---

Body text here.
`
	s, err := parseSkill("test-skill", content)
	if err != nil {
		t.Fatal(err)
	}
	if s.ID != "test-skill" || s.Category != model.CategorySecurity {
		t.Fatalf("parsed skill = %+v", s)
	}
	if s.SystemPrompt != "Body text here." {
		t.Errorf("prompt body = %q", s.SystemPrompt)
	}
	if len(s.Tools) != 1 || s.Tools[0] != "read_file" {
		t.Errorf("tools = %v", s.Tools)
	}
}

func TestParseSkillNoFrontmatter(t *testing.T) {
	s, err := parseSkill("plain", "just a prompt body")
	if err != nil {
		t.Fatal(err)
	}
	if s.ID != "plain" || s.SystemPrompt != "just a prompt body" {
		t.Fatalf("skill = %+v", s)
	}
	if s.Category != model.CategoryQuality {
		t.Errorf("default category = %q, want quality", s.Category)
	}
}
