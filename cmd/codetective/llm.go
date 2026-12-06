package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/Eng-Elias/codetective/internal/ai"
	"github.com/Eng-Elias/codetective/internal/config"
)

// llmSettings maps the yaml llm: block onto runtime ai.Settings.
// Flag-level overrides are applied by callers before this runs.
func llmSettings(l config.LLM) ai.Settings {
	agents := map[string]string{}
	for name, m := range map[string]string{
		"review": l.Agents.Review.Model,
		"triage": l.Agents.Triage.Model,
		"fix":    l.Agents.Fix.Model,
	} {
		if m != "" {
			agents[name] = m
		}
	}
	return ai.Settings{
		Provider:    l.Provider,
		BaseURL:     l.BaseURL,
		APIKeyEnv:   l.APIKeyEnv,
		Model:       l.Model,
		AgentModels: agents,
		Temperature: l.Temperature,
		MaxTokens:   l.MaxTokens,
		Timeout:     time.Duration(l.TimeoutSec) * time.Second,
		MaxRetries:  l.MaxRetries,
		MaxCalls:    l.MaxCalls,
		TokenBudget: int64(l.MaxTotalTokens),
		SessionID:   l.SessionID,
	}
}

func llmCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "llm",
		Short: "LLM provider tools for the AI layer",
	}
	cmd.AddCommand(llmDoctorCmd())
	return cmd
}

func llmDoctorCmd() *cobra.Command {
	var apiKeyEnv string
	cmd := &cobra.Command{
		Use:   "doctor [path]",
		Short: "Check LLM setup: config, credentials, reachability, auth, model, completion",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			repoRoot := "."
			if len(args) == 1 {
				repoRoot = args[0]
			}
			absRoot, err := filepath.Abs(repoRoot)
			if err != nil {
				return err
			}
			cfg, err := config.Load(absRoot)
			if err != nil {
				return fmt.Errorf("config: %w", err)
			}
			cfg.ApplyEnv()
			if err := cfg.ValidateLLM(); err != nil {
				return err
			}
			for _, w := range cfg.Warnings {
				fmt.Fprintf(os.Stderr, "⚠ %s\n", w)
			}
			if cmd.Flags().Changed("api-key-env") {
				cfg.LLM.APIKeyEnv = apiKeyEnv
			}

			report := ai.RunDoctor(cmd.Context(), llmSettings(cfg.LLM))
			printDoctorReport(report)
			if !report.OK {
				return &exitError{code: 1, msg: "codetective llm doctor: checks failed"}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&apiKeyEnv, "api-key-env", "", "env var holding the API key (overrides llm.api_key_env)")
	return cmd
}

func printDoctorReport(r ai.DoctorReport) {
	fmt.Printf("codetective llm doctor\n")
	fmt.Printf("  provider:  %s\n", valueOr(r.Provider, "(not set)"))
	fmt.Printf("  endpoint:  %s\n", valueOr(r.Endpoint, "(default)"))
	fmt.Printf("  model:     %s\n", valueOr(r.Model, "(auto)"))
	if r.APIKeyEnv != "" {
		fmt.Printf("  api key:   env %s (%s)\n", r.APIKeyEnv, map[bool]string{true: "set", false: "not set"}[r.KeySet])
	}
	fmt.Println()
	for _, c := range r.Checks {
		mark := "✓"
		if !c.OK {
			mark = "✗"
		}
		fmt.Printf("  %s %-12s %s\n", mark, c.Name, c.Detail)
		if c.Hint != "" {
			fmt.Printf("      → %s\n", c.Hint)
		}
	}
	fmt.Println()
	if r.OK {
		fmt.Println("LLM setup looks good.")
	} else {
		fmt.Println("LLM setup has problems — see ✗ checks above.")
	}
}

func valueOr(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
