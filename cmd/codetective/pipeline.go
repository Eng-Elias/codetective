package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/Eng-Elias/codetective/internal/baseline"
	"github.com/Eng-Elias/codetective/internal/config"
	"github.com/Eng-Elias/codetective/internal/diff"
	"github.com/Eng-Elias/codetective/internal/model"
	"github.com/Eng-Elias/codetective/internal/runners"
)

// collectOpts carries the scan-shaping inputs shared by 'scan' and
// 'fix': diff scope, scanner selection, and the AI-layer switches.
type collectOpts struct {
	RepoRoot, Base, Head string
	ScannerSel           string
	FullScan             bool
	Verbose              bool
	AIReview             bool
	SkillsSel            string
	TriageMode           string // auto|on|off — triageOn already resolved by caller? no: resolved here
	APIKeyEnv            string
	MaxLLMCalls          int
	MaxLLMTokens         int
	// IgnoreFPs are baseline ignore markers — matching findings are
	// dropped before AI triage so they cost no tokens and stay out
	// of the triage narrative.
	IgnoreFPs map[string]bool
}

// scanResult is the findings pipeline output before rendering/publishing.
type scanResult struct {
	Merged    []model.Finding // all findings incl. triage-dropped
	Visible   []model.Finding // report/comment/SARIF/exit-code set
	DiffMap   diff.Map        // nil for full scans
	Narrative string          // triage "what matters" (empty when off/failed)
	// EmptyDiff is true when --base was given but the diff has no
	// changes — callers should emit the empty report and stop.
	EmptyDiff bool
}

// loadRepoConfig reads codetective.yaml over defaults, applies env
// overrides, prints config warnings, and applies the shared AI-layer
// flag overrides (api-key-env / max-llm-*). Publish/report flag
// overrides stay with the caller.
func loadRepoConfig(repoRoot, apiKeyEnv string, maxLLMCalls, maxLLMTokens int, flagsChanged func(name string) bool) (*config.Config, error) {
	cfg, err := config.Load(repoRoot)
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	cfg.ApplyEnv()
	if flagsChanged("api-key-env") {
		cfg.LLM.APIKeyEnv = apiKeyEnv
		cfg.LLM.APIKeyEnvFromFile = false // flag is operator-controlled
	}
	if flagsChanged("max-llm-calls") {
		cfg.LLM.MaxCalls = maxLLMCalls
	}
	if flagsChanged("max-llm-tokens") {
		cfg.LLM.MaxTotalTokens = maxLLMTokens
	}
	for _, w := range cfg.Warnings {
		fmt.Fprintf(os.Stderr, "⚠ %s\n", w)
	}
	return cfg, nil
}

// validateAIFlags checks the AI-layer flag combinations shared by scan
// and fix. Returns whether triage should run.
func validateAIFlags(cfg *config.Config, aiReview, fullScan bool, base, triageMode string) (bool, error) {
	if err := cfg.ValidateLLM(); err != nil {
		return false, err
	}
	if aiReview {
		if base == "" {
			return false, fmt.Errorf("--ai-review reviews the PR diff — pass --base <ref> (or set it in CI)")
		}
		if fullScan {
			return false, fmt.Errorf("--ai-review is diff-scoped and incompatible with --full-scan")
		}
	}
	switch triageMode {
	case "auto", "on", "off":
	default:
		return false, fmt.Errorf("--triage %q invalid — use auto|on|off", triageMode)
	}
	triageOn := triageMode == "on" || (triageMode == "auto" && cfg.LLM.Enabled())
	if triageMode == "on" && !cfg.LLM.Enabled() {
		return false, fmt.Errorf("--triage on needs the llm: config block — run 'codetective llm doctor'")
	}
	return triageOn, nil
}

// collectFindings runs the deterministic scanners plus the optional AI
// review agent and triage, returning merged + visible finding sets.
// Shared verbatim by 'scan' (which then renders/publishes) and 'fix'
// (which applies suggested patches).
func collectFindings(ctx context.Context, cfg *config.Config, o collectOpts) (*scanResult, error) {
	sel, err := runners.Select(o.ScannerSel, cfg.DisabledSet())
	if err != nil {
		return nil, err
	}
	if len(sel) == 0 {
		return nil, fmt.Errorf("no scanners enabled")
	}

	rulesDirs, err := findRulesDirs(o.RepoRoot)
	if err != nil {
		return nil, err
	}

	// diff scoping: --base triggers it unless --full-scan
	var diffMap diff.Map
	var changedFiles []string
	if o.Base != "" && !o.FullScan {
		diffMap, err = diff.ChangedLines(o.RepoRoot, o.Base, o.Head)
		if err != nil {
			return nil, err // infra error — exit 2
		}
		changedFiles = diffMap.Files()
		// path_instructions skip globs also scope the scanners
		if len(cfg.SkipGlobs()) > 0 {
			filtered := changedFiles[:0]
			for _, f := range changedFiles {
				if !cfg.PathSkip(f) {
					filtered = append(filtered, f)
				}
			}
			changedFiles = filtered
		}
		if len(changedFiles) == 0 {
			return &scanResult{EmptyDiff: true, DiffMap: diffMap}, nil
		}
		if o.Verbose {
			fmt.Fprintf(os.Stderr, "▸ diff scope: %d file(s) changed\n", len(changedFiles))
		}
	}

	names := make([]string, 0, len(sel))
	for _, r := range sel {
		names = append(names, r.Name())
	}
	if o.Verbose {
		fmt.Fprintf(os.Stderr, "▸ running %d scanner(s) in parallel: %s\n", len(sel), strings.Join(names, ", "))
	}
	outcomes := runners.RunAll(ctx, sel, runners.RunOpts{
		RepoRoot:     o.RepoRoot,
		RulesDirs:    rulesDirs,
		TimeoutSec:   cfg.Scanners.TimeoutSec,
		ChangedFiles: changedFiles,
		ScannerArgs:  cfg.Scanners.Args,
	})

	findings, warnings, ranOK, failed := runners.Summarize(outcomes)
	for _, w := range warnings {
		fmt.Fprintf(os.Stderr, "⚠ %s\n", w)
	}
	if o.Verbose {
		for _, oc := range outcomes {
			switch {
			case oc.Skip != "":
				fmt.Fprintf(os.Stderr, "  %s: skipped\n", oc.Runner)
			case oc.Err != nil:
				fmt.Fprintf(os.Stderr, "  %s: failed: %v\n", oc.Runner, oc.Err)
			default:
				fmt.Fprintf(os.Stderr, "  %s: %d findings (%s)\n", oc.Runner, len(oc.Findings), oc.SARIFPath)
			}
		}
	}
	// all-fail = infra error, exit 2 — partial results are fine
	if ranOK == 0 && failed > 0 {
		return nil, fmt.Errorf("all scanners failed")
	}

	merged := model.Dedupe(findings)
	merged = cfg.FilterPaths(merged)
	merged = cfg.FilterMinSeverity(merged)

	// diff filter: keep only findings inside the diff
	if diffMap != nil {
		before := len(merged)
		merged = diff.FilterFindings(merged, diffMap, cfg.Diff.ContextLines)
		if o.Verbose {
			fmt.Fprintf(os.Stderr, "▸ diff filter: %d → %d findings (context_lines=%d)\n",
				before, len(merged), cfg.Diff.ContextLines)
		}
	}

	// Endpoint trust: in CI a PR-controlled codetective.yaml could aim
	// LLM traffic (code + credentials) at an attacker endpoint. Explicit
	// AI requests fail loudly; auto modes degrade to deterministic-only.
	if ok, reason := llmEndpointTrusted(cfg); !ok {
		fmt.Fprintf(os.Stderr, "⚠ %s\n", reason)
		if o.AIReview {
			return nil, fmt.Errorf("--ai-review refused: %s", reason)
		}
		if o.TriageMode == "on" {
			return nil, fmt.Errorf("--triage on refused: %s", reason)
		}
		o.TriageMode = "off"
	}

	// AI review agent: diff-aware findings from the llm: config
	if o.AIReview {
		// --skills flag wins; otherwise the review profile picks the
		// persona set (chill drops style, strict keeps everything).
		skillsSel := o.SkillsSel
		if skillsSel == "" {
			skillsSel = cfg.ProfileSkills()
		}
		aiRes, err := runAIReview(ctx, cfg, o.RepoRoot, o.Base, o.Head, diffMap, skillsSel, o.Verbose)
		if err != nil {
			return nil, err
		}
		aiFindings := cfg.FilterPaths(aiRes.Findings)
		merged = model.Dedupe(append(merged, aiFindings...))
		if diffMap != nil {
			merged = diff.FilterFindings(merged, diffMap, cfg.Diff.ContextLines)
		}
		if o.Verbose {
			fmt.Fprintf(os.Stderr, "▸ %s\n", aiRes.String())
			for _, w := range aiRes.Warnings {
				fmt.Fprintf(os.Stderr, "⚠ %s\n", w)
			}
		}
	}

	// '@codetective ignore' markers: drop matching findings before
	// triage so ignored issues cost no LLM tokens and never reach
	// the narrative. main.go re-checks post-triage as a safety net.
	if len(o.IgnoreFPs) > 0 {
		if kept := baseline.WithoutFPs(merged, o.IgnoreFPs); len(kept) != len(merged) {
			if o.Verbose {
				fmt.Fprintf(os.Stderr, "▸ baseline: %d finding(s) ignored\n", len(merged)-len(kept))
			}
			merged = kept
		}
	}

	// AI triage: verdicts on the full merged set (scanner + AI
	// review). Dropped findings stay in JSON/--show-dropped but
	// leave report, comment, SARIF, and the exit-code decision.
	triageOn := o.TriageMode == "on" || (o.TriageMode == "auto" && cfg.LLM.Enabled())
	if o.TriageMode == "on" && !cfg.LLM.Enabled() {
		return nil, fmt.Errorf("--triage on needs the llm: config block — run 'codetective llm doctor'")
	}
	res := &scanResult{Merged: merged, DiffMap: diffMap}
	if triageOn {
		tres, err := runTriage(ctx, cfg, o.RepoRoot, merged, o.Verbose)
		if err != nil {
			return nil, err
		}
		res.Merged = tres.Findings
		res.Narrative = model.SanitizeText(tres.Narrative)
		if o.Verbose {
			fmt.Fprintf(os.Stderr, "▸ triage: %d/%d batches ok, %d unreviewed, narrative=%v\n",
				tres.Completed, tres.Batches, tres.Unreviewed, tres.Narrative != "")
			for _, w := range tres.Warnings {
				fmt.Fprintf(os.Stderr, "⚠ %s\n", w)
			}
		}
	}
	// Output-side trust boundary: redact secrets and strip report
	// sentinels/control chars from every untrusted text field before
	// anything renders, publishes, or feeds 'codetective fix'.
	model.SanitizeFindings(res.Merged)
	res.Visible = model.VisibleFindings(res.Merged)
	return res, nil
}
