package main

import (
	"testing"
	"time"

	"github.com/Eng-Elias/codetective/internal/config"
)

func TestLLMSettingsMapping(t *testing.T) {
	temp := 0.3
	l := config.LLM{
		Provider:       "ollama",
		BaseURL:        "http://localhost:11434/v1",
		Model:          "qwen3-coder:30b",
		APIKeyEnv:      "OLLAMA_KEY",
		Temperature:    &temp,
		MaxTokens:      4096,
		TimeoutSec:     45,
		MaxRetries:     3,
		MaxCalls:       25,
		MaxTotalTokens: 100000,
		Agents: config.LLMAgents{
			Review: config.AgentLLM{Model: "review-m"},
			Triage: config.AgentLLM{Model: ""}, // empty override must not register
		},
	}
	s := llmSettings(l)
	if s.Provider != "ollama" || s.BaseURL != "http://localhost:11434/v1" {
		t.Errorf("provider/base = %q %q", s.Provider, s.BaseURL)
	}
	if s.Model != "qwen3-coder:30b" || s.APIKeyEnv != "OLLAMA_KEY" {
		t.Errorf("model/keyenv = %q %q", s.Model, s.APIKeyEnv)
	}
	if s.Temperature == nil || *s.Temperature != 0.3 {
		t.Errorf("temperature = %v", s.Temperature)
	}
	if s.MaxTokens != 4096 || s.Timeout != 45*time.Second || s.MaxRetries != 3 {
		t.Errorf("limits = %d/%v/%d", s.MaxTokens, s.Timeout, s.MaxRetries)
	}
	if s.MaxCalls != 25 || s.TokenBudget != 100000 {
		t.Errorf("budgets = %d/%d", s.MaxCalls, s.TokenBudget)
	}
	if s.AgentModels["review"] != "review-m" {
		t.Errorf("agent models = %v", s.AgentModels)
	}
	if _, ok := s.AgentModels["triage"]; ok {
		t.Error("empty triage override should not register")
	}
	if got := s.ModelFor("review"); got != "review-m" {
		t.Errorf("ModelFor(review) = %q", got)
	}
	if got := s.ModelFor("triage"); got != "qwen3-coder:30b" {
		t.Errorf("ModelFor(triage) = %q, want shared model", got)
	}
}
