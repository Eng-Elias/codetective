package main

import (
	"context"
	"fmt"
	"os"

	"github.com/Eng-Elias/codetective/internal/ai"
	"github.com/Eng-Elias/codetective/internal/ai/fix"
	"github.com/Eng-Elias/codetective/internal/ai/review"
	"github.com/Eng-Elias/codetective/internal/ai/triage"
	"github.com/Eng-Elias/codetective/internal/config"
	"github.com/Eng-Elias/codetective/internal/diff"
	"github.com/Eng-Elias/codetective/internal/model"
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
	// path_instructions: skip globs drop matching diff sections;
	// instruction texts are appended to matching file blocks.
	var notes []review.PathNote
	for _, pi := range cfg.PathInstructions {
		if !pi.Skip && pi.Instruction != "" {
			notes = append(notes, review.PathNote{Glob: pi.Path, Text: pi.Instruction})
		}
	}
	res, err := review.Review(ctx, review.Options{
		Client:     client,
		RepoRoot:   repoRoot,
		DiffText:   diffText,
		DiffMap:    diffMap,
		Skills:     skills,
		Logf:       logf,
		SkipGlobs:  cfg.SkipGlobs(),
		PathNotes:  notes,
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// runFixSuggest gap-fills SuggestedFix patches onto visible findings
// that don't already carry one (review/triage may have emitted fixes
// inline). Used by 'codetective fix' — scan leaves generation to the
// agents' inline output to keep scan-time LLM cost down.
func runFixSuggest(ctx context.Context, cfg *config.Config, repoRoot string, findings []model.Finding, verbose bool) (*fix.Result, error) {
	settings := llmSettings(cfg.LLM)
	settings.UsageLog = nil
	if verbose {
		settings.UsageLog = os.Stderr
	}
	client, err := ai.NewClient(settings)
	if err != nil {
		return nil, err
	}
	if cfg.LLM.ModelFor("fix") == "" {
		return nil, fmt.Errorf("llm model not configured: set llm.model or llm.agents.fix.model")
	}
	logf := func(string, ...any) {}
	if verbose {
		logf = func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, "  "+format+"\n", args...)
		}
	}
	return fix.Suggest(ctx, fix.Options{
		Client:   client,
		RepoRoot: repoRoot,
		Findings: findings,
		Logf:     logf,
	})
}

// runTriage executes the report reviewer over the merged finding set.
// Verdicts are applied onto the returned slice; unreviewed findings
// (budget/parse failures) stay visible — triage never hides what it
// didn't see.
func runTriage(ctx context.Context, cfg *config.Config, repoRoot string, findings []model.Finding, verbose bool) (*triage.Result, error) {
	settings := llmSettings(cfg.LLM)
	settings.UsageLog = nil
	if verbose {
		settings.UsageLog = os.Stderr
	}
	client, err := ai.NewClient(settings)
	if err != nil {
		return nil, err
	}
	if cfg.LLM.ModelFor("triage") == "" {
		return nil, fmt.Errorf("llm model not configured: set llm.model or llm.agents.triage.model")
	}
	logf := func(string, ...any) {}
	if verbose {
		logf = func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, "  "+format+"\n", args...)
		}
	}
	return triage.Triage(ctx, triage.Options{
		Client:   client,
		RepoRoot: repoRoot,
		Findings: findings,
		Logf:     logf,
	})
}
