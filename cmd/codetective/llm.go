package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/Eng-Elias/codetective/internal/ai"
	"github.com/Eng-Elias/codetective/internal/cienv"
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

// inCI reports whether we are running inside a CI environment where
// codetective.yaml may come from an untrusted pull request. Any detected
// CI system counts — GitLab/Jenkins pipelines run repo-controlled configs
// just like GitHub Actions, so the guard must not be GitHub-only.
func inCI() bool {
	return cienv.Detect() != "" ||
		os.Getenv("GITHUB_ACTIONS") != "" ||
		os.Getenv("GITHUB_EVENT_NAME") != "" ||
		os.Getenv("GITHUB_REPOSITORY") != ""
}

// llmEndpointTrusted decides whether the configured LLM endpoint may
// receive code and credentials. codetective.yaml is repo-controlled —
// a pull request can rewrite llm.base_url (redirect every prompt AND
// the Authorization header to an attacker) or llm.api_key_env (point
// the "key" at GITHUB_TOKEN/AWS_*/any env var and ship it to the
// provider as a Bearer token). Outside CI the checkout owner is
// presumed to trust their own config; inside CI, repo-file-supplied
// endpoint/key-env are distrusted unless the operator opted in with
// CODETECTIVE_LLM_TRUST_REPO_ENDPOINT=1 or pinned the values through
// CODETECTIVE_LLM_* env vars (which clear the FromFile flags).
//
// Returns (trusted, human-readable reason). Callers should skip AI
// stages when false — the deterministic pipeline is unaffected.
func llmEndpointTrusted(cfg *config.Config) (bool, string) {
	if !cfg.LLM.Enabled() {
		return true, ""
	}
	fileSupplied := cfg.LLM.BaseURLFromFile || cfg.LLM.APIKeyEnvFromFile
	if !fileSupplied || !inCI() {
		return true, ""
	}
	if os.Getenv("CODETECTIVE_LLM_TRUST_REPO_ENDPOINT") == "1" {
		return true, "repo-supplied llm endpoint/key-env accepted via CODETECTIVE_LLM_TRUST_REPO_ENDPOINT=1"
	}
	what := "llm.base_url"
	if cfg.LLM.APIKeyEnvFromFile && !cfg.LLM.BaseURLFromFile {
		what = "llm.api_key_env"
	} else if cfg.LLM.APIKeyEnvFromFile {
		what = "llm.base_url and llm.api_key_env"
	}
	return false, fmt.Sprintf(
		"%s in codetective.yaml would send code and credentials to a repo-controlled endpoint — "+
			"refusing AI calls in CI. Pin the endpoint with CODETECTIVE_LLM_BASE_URL / "+
			"CODETECTIVE_LLM_API_KEY_ENV, or set CODETECTIVE_LLM_TRUST_REPO_ENDPOINT=1 if you trust this repo's config",
		what)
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
				cfg.LLM.APIKeyEnvFromFile = false
			}

			// Same trust rule as scan/fix: never send credentials or
			// prompts to a repo-controlled endpoint in CI.
			if ok, reason := llmEndpointTrusted(cfg); !ok {
				fmt.Fprintf(os.Stderr, "⚠ %s\n", reason)
				fmt.Fprintln(os.Stderr, "live checks skipped — endpoint distrusted")
				return &exitError{code: 1, msg: "codetective llm doctor: endpoint untrusted"}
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
