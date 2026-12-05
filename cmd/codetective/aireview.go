package main

import (
	"context"
	"fmt"
	"os"

	"github.com/Eng-Elias/codetective/internal/ai"
	"github.com/Eng-Elias/codetective/internal/ai/review"
	"github.com/Eng-Elias/codetective/internal/config"
	"github.com/Eng-Elias/codetective/internal/diff"
)

// aiReviewDiffContext is the -U<n> context for the review diff — wider
// than scanner scoping needs, narrower than whole files.
const aiReviewDiffContext = 10

// runAIReview executes the review agent over the base...head diff and
// returns normalized findings ready to merge into the scan results.
func runAIReview(ctx context.Context, cfg *config.Config, repoRoot, base, head string, diffMap diff.Map, skillsSel string, verbose bool) (*review.Result, error) {
	if !cfg.LLM.Enabled() {
		return nil, fmt.Errorf("--ai-review needs the llm: config block (provider/model) — run 'codetective llm doctor' to verify your setup")
	}
	settings := llmSettings(cfg.LLM)
	settings.UsageLog = nil
	if verbose {
		settings.UsageLog = os.Stderr
	}
	client, err := ai.NewClient(settings)
	if err != nil {
		return nil, err
	}
	if cfg.LLM.ModelFor("review") == "" {
		return nil, fmt.Errorf("llm model not configured: set llm.model or llm.agents.review.model")
	}

	skills, err := review.LoadBuiltin()
	if err != nil {
		return nil, fmt.Errorf("load review skills: %w", err)
	}
	skills, err = review.Select(skills, skillsSel)
	if err != nil {
		return nil, err
	}

	diffText, err := diff.Text(repoRoot, base, head, aiReviewDiffContext)
	if err != nil {
		return nil, err
	}

	logf := func(string, ...any) {}
	if verbose {
		logf = func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, "  "+format+"\n", args...)
		}
	}
	res, err := review.Review(ctx, review.Options{
		Client:   client,
		RepoRoot: repoRoot,
		DiffText: diffText,
		DiffMap:  diffMap,
		Skills:   skills,
		Logf:     logf,
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}
