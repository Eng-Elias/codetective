package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Eng-Elias/codetective/internal/baseline"
	"github.com/Eng-Elias/codetective/internal/cienv"
	"github.com/Eng-Elias/codetective/internal/config"
	"github.com/Eng-Elias/codetective/internal/diff"
	"github.com/Eng-Elias/codetective/internal/model"
	"github.com/Eng-Elias/codetective/internal/publish"
	"github.com/Eng-Elias/codetective/internal/publish/annotations"
	ghpublish "github.com/Eng-Elias/codetective/internal/publish/github"
	"github.com/Eng-Elias/codetective/internal/publish/gitlab"
	"github.com/Eng-Elias/codetective/internal/publish/registry"
	"github.com/Eng-Elias/codetective/internal/report"
	"github.com/Eng-Elias/codetective/internal/runners"
)

var version = "dev"

// exitError carries a process exit code through cobra's error path.
type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := rootCmd().ExecuteContext(ctx)
	if err == nil {
		return
	}
	var ee *exitError
	if errors.As(err, &ee) {
		if ee.msg != "" {
			fmt.Fprintln(os.Stderr, ee.msg)
		}
		os.Exit(ee.code)
	}
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(2)
}

func rootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "codetective",
		Short:         "Open-source AI code review — scanners + agents, one report",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(scanCmd(), initCmd(), versionCmd(), scannersCmd(), installScannersCmd(), llmCmd(), fixCmd(), commandCmd())
	return root
}

func scanCmd() *cobra.Command {
	var base, head, format, scannerSel, failOn, sarifOutput, outputPath string
	var publishProvider, token, repoSlug, commentMode, uploadSARIFMode, checkName string
	var baselinePath, baselineRef, failOnScope string
	var updateBaseline, reTriage bool
	var apiKeyEnv string
	var prNumber, maxLLMCalls, maxLLMTokens int
	var fullScan, verbose, dryRun, annotationsEnabled, aiReview, showDropped bool
	var skillsSel, triageMode string
	cmd := &cobra.Command{
		Use:   "scan [path]",
		Short: "Scan a repo: scanners -> normalize -> dedup -> report",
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
			repoRoot = absRoot

			// config precedence: flag > env > file > default
			cfg, err := loadRepoConfig(repoRoot, apiKeyEnv, maxLLMCalls, maxLLMTokens, cmd.Flags().Changed)
			if err != nil {
				return err
			}
			cfg.ApplyFlags(format, failOn)
			if outputPath != "" {
				cfg.Report.Output = outputPath
			}
			if uploadSARIFMode != "" {
				cfg.Publish.SARIFUpload = uploadSARIFMode
			}
			if cmd.Flags().Changed("annotations") {
				cfg.Publish.Annotations = annotationsEnabled
			}
			if err := cfg.ValidateFailOn(); err != nil {
				return err
			}
			if err := cfg.ValidateProfileAndInstructions(); err != nil {
				return err
			}
			if err := cfg.ValidatePublish(); err != nil {
				return err
			}
			if _, err := validateAIFlags(cfg, aiReview, fullScan, base, triageMode); err != nil {
				return err
			}
			// CODETECTIVE_BASELINE env is the CI-friendly way to enable
			// baseline tracking without repeating the flag.
			if baselinePath == "" {
				baselinePath = os.Getenv("CODETECTIVE_BASELINE")
			}
			if updateBaseline && baselinePath == "" {
				return fmt.Errorf("--update-baseline requires --baseline <path> (or CODETECTIVE_BASELINE)")
			}
			if failOnScope != "" && failOnScope != "new" && failOnScope != "all" {
				return fmt.Errorf("--fail-on-scope %q invalid — use new|all", failOnScope)
			}

			// --publish "" and "auto" auto-detect the provider from CI
			// env; "none"/"off" disables the comment. Auto detection is
			// lenient — an unresolved target degrades to a warning so
			// plain `codetective scan` keeps working in CI. Explicit
			// --publish <name> and --check-name stay strict.
			//
			// --check-name shares the resolved provider for a commit
			// status; on its own it stays status-only like before.
			autoMode := publishProvider == "" || publishProvider == "auto"
			explicitProvider := !autoMode && publishProvider != "none" && publishProvider != "off"
			// detectProvider resolves the publish backend: SCM-specific
			// CI env first, then — on Jenkins/generic CI change-request
			// builds — the SCM host from the git remote. The remote
			// fallback is gated on change-request context so plain
			// branch pipelines stay silent.
			// remoteRepo is set when auto-detection identified the SCM
			// from the git remote — only then may it feed --repo,
			// so SCM-specific env (e.g. GHE GITHUB_REPOSITORY) always
			// wins over the remote URL.
			var remoteRepo string
			detectProvider := func() string {
				if name := registry.Auto(); name != "" {
					return name
				}
				if cienv.Detect() == "" {
					return ""
				}
				if _, ok := cienv.DetectChange(); !ok {
					return ""
				}
				remote := cienv.RepoRemote(repoRoot)
				name := registry.ProviderForRemote(remote)
				if name != "" {
					remoteRepo = remote
				}
				return name
			}
			providerName := publishProvider
			switch {
			case autoMode:
				providerName = detectProvider()
			case publishProvider == "none" || publishProvider == "off":
				providerName = ""
			}
			// The comment follows --publish; --check-name alone keeps
			// its historic status-only behavior, and --publish none
			// never comments even when a status provider is detected.
			commentWanted := providerName != "" &&
				publishProvider != "none" && publishProvider != "off" &&
				!(checkName != "" && publishProvider == "")
			if checkName != "" && providerName == "" {
				providerName = detectProvider()
				if providerName == "" {
					return fmt.Errorf("--check-name requires a publish provider: pass --publish auto|%s or run in a supported CI environment", registry.NamesList())
				}
			}
			strict := explicitProvider || checkName != ""
			switch commentMode {
			case "create", "update", "replace":
			default:
				return fmt.Errorf("comment mode %q invalid — use create|update|replace", commentMode)
			}

			var pubClient publish.ProviderClient
			var publishOpts *publish.Options
			if providerName != "" {
				// Jenkins/generic CI has no slug env — when auto-detect
				// resolved the SCM from the git remote, hand the remote
				// URL to the provider, which reduces it to a slug or
				// project path.
				if repoSlug == "" {
					repoSlug = remoteRepo
				}
				prov, err := registry.Lookup(providerName)
				if err != nil {
					return err
				}
				target, err := prov.ResolveTarget(repoSlug, prNumber, token)
				switch {
				case err == nil:
				case dryRun:
					// dry-run renders the body without API calls, so a
					// partial target is fine (historic behavior).
				default:
					if strict {
						return err
					}
					fmt.Fprintf(os.Stderr, "⚠ %s publish target unresolved: %v — publishing skipped\n", providerName, err)
					providerName = ""
				}
				if providerName != "" {
					if target.CommitSHA == "" {
						target.CommitSHA = resolveCommitSHA(repoRoot, head)
					}
					pubClient, err = prov.NewClient(target, "", version)
					if err != nil {
						return err
					}
					if commentWanted {
						publishOpts = &publish.Options{
							Provider: providerName,
							Target:   target,
							Mode:     commentMode,
							DryRun:   dryRun,
							Version:  version,
						}
					}
				}
			}

			publishCheck := func(findings []model.Finding) {
				if checkName == "" || dryRun || pubClient == nil {
					return
				}
				state := "success"
				description := fmt.Sprintf("%d finding(s); below fail_on=%s", len(findings), cfg.Thresholds.FailOn)
				if cfg.ShouldFail(findings) {
					state = "failure"
					description = fmt.Sprintf("%d finding(s) at or above fail_on=%s", len(findings), cfg.Thresholds.FailOn)
				}
				if err := pubClient.Status(cmd.Context(), publish.StatusOptions{
					Name:        checkName,
					State:       state,
					Description: description,
					TargetURL:   pubClient.RunURL(),
					Version:     version,
				}); err != nil {
					fmt.Fprintf(os.Stderr, "⚠ commit status %q not published: %v\n", checkName, err)
				}
			}

			// Jenkins/generic CI PR builds expose the target branch via
			// CHANGE_TARGET — default --base to it so diff scoping works
			// without flags. GitHub Actions and GitLab CI keep their
			// explicit-flag behavior.
			if base == "" {
				switch cienv.Detect() {
				case "jenkins", "generic":
					if cr, ok := cienv.DetectChange(); ok && cr.Target != "" {
						base = cr.Target
					}
				}
			}

			// Baseline store loads before the scan so '@codetective
			// ignore' markers can suppress findings before AI triage —
			// ignored issues then cost no tokens and stay out of the
			// narrative. Deltas/verdict-restore still run post-scan.
			var blStore *baseline.Store
			if baselinePath != "" {
				var err error
				if baselineRef != "" {
					blStore, err = baseline.LoadGit(repoRoot, baselineRef, baselinePath)
				} else {
					blStore, err = baseline.Load(baselinePath)
				}
				if err != nil {
					return err
				}
			}
			var ignoreFPs map[string]bool
			if blStore != nil {
				ignoreFPs = baseline.IgnoredFPs(blStore)
			}

			res, err := collectFindings(cmd.Context(), cfg, collectOpts{
				RepoRoot: repoRoot, Base: base, Head: head, ScannerSel: scannerSel,
				FullScan: fullScan, Verbose: verbose, AIReview: aiReview,
				SkillsSel: skillsSel, TriageMode: triageMode,
				APIKeyEnv: apiKeyEnv, MaxLLMCalls: maxLLMCalls, MaxLLMTokens: maxLLMTokens,
				IgnoreFPs: ignoreFPs,
			})
			if err != nil {
				return err
			}
			if res.EmptyDiff {
				fmt.Fprintln(os.Stderr, "no changes in diff — nothing to scan")
				if err := writeOutputAndPublish(cmd.Context(), nil, nil, cfg, outputMeta{Scope: "added", Base: base, Head: head, RepoRoot: repoRoot, SARIFOutput: sarifOutput}, publishOpts, res.DiffMap); err != nil {
					return err
				}
				publishCheck(nil)
				return nil
			}

			scope := "full"
			if res.DiffMap != nil {
				scope = "added"
			}

			// Baseline: restore triage verdicts this run did not
			// re-decide, and diff new/existing/fixed. Deltas classify
			// over res.Merged (incl. dropped) so hidden findings never
			// look "fixed". The store was loaded pre-scan for the
			// ignore filter; ignored findings are already gone from
			// res.Merged, so WithoutIgnored is a safety net here.
			var delta *baseline.Delta
			if blStore != nil {
				// '@codetective ignore <fp>' markers hide matching
				// findings entirely — before verdicts and deltas.
				if n := len(res.Merged) - len(baseline.WithoutIgnored(res.Merged, blStore)); n > 0 {
					res.Merged = baseline.WithoutIgnored(res.Merged, blStore)
					res.Visible = model.VisibleFindings(res.Merged)
					if verbose {
						fmt.Fprintf(os.Stderr, "▸ baseline: %d finding(s) ignored via baseline\n", n)
					}
				}
				// drift check runs BEFORE verdict restore so only this
				// run's fresh verdicts count as "current" provenance
				if sm, sh, cm, ch := blStore.TriageDrift(res.Merged); sm != "" && cm != "" && (sm != cm || sh != ch) {
					fmt.Fprintf(os.Stderr, "⚠ baseline triage drift: stored model=%s prompt=%s, current model=%s prompt=%s — remembered verdicts may be stale\n",
						sm, shortHash(sh), cm, shortHash(ch))
				}
				if !reTriage {
					if n := baseline.RestoreVerdicts(res.Merged, blStore); n > 0 {
						if verbose {
							fmt.Fprintf(os.Stderr, "▸ baseline: restored %d triage verdict(s)\n", n)
						}
						res.Visible = model.VisibleFindings(res.Merged)
					}
				} else if verbose {
					fmt.Fprintln(os.Stderr, "▸ baseline: --re-triage set — remembered verdicts ignored")
				}
				delta = blStore.Compare(res.Merged)
				if verbose {
					fmt.Fprintf(os.Stderr, "▸ baseline: %d new, %d existing, %d fixed\n",
						len(delta.New), len(delta.Existing), len(delta.Fixed))
				}
			}

			// fail_on scope: with a baseline, gate on NEW findings by
			// default so pre-existing debt doesn't fail every run;
			// --fail-on-scope all restores the old behavior.
			gateFindings := res.Visible
			if delta != nil {
				switch failOnScope {
				case "", "new":
					gateFindings = nil
					for _, f := range res.Visible {
						if delta.IsNew(f.Fingerprint) {
							gateFindings = append(gateFindings, f)
						}
					}
				}
			}

			if err := writeOutputAndPublish(cmd.Context(), res.Merged, res.Visible, cfg, outputMeta{Scope: scope, Base: base, Head: head, RepoRoot: repoRoot, SARIFOutput: sarifOutput, Narrative: res.Narrative, ShowDropped: showDropped, Baseline: delta}, publishOpts, res.DiffMap); err != nil {
				return err
			}

			if updateBaseline {
				writePath := baselinePath
				if baselineRef != "" {
					writePath = filepath.Join(repoRoot, filepath.FromSlash(baselinePath))
				}
				commitSHA := resolveCommitSHA(repoRoot, head)
				ns := baseline.FromFindings(res.Merged, commitSHA, blStore)
				if err := baseline.Save(writePath, ns); err != nil {
					return err
				}
				fmt.Fprintf(os.Stderr, "▸ baseline updated: %s (%d findings)\n", writePath, len(ns.Findings))
			}

			shouldFail := cfg.ShouldFail(gateFindings)
			publishCheck(gateFindings)

			// exit codes: 0 clean/below threshold, 1 findings >= fail_on
			if shouldFail {
				return &exitError{
					code: 1,
					msg:  fmt.Sprintf("codetective: %d finding(s) at or above fail_on=%s", len(res.Visible), cfg.Thresholds.FailOn),
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&base, "base", "", "base ref for diff scoping")
	cmd.Flags().StringVar(&head, "head", "HEAD", "head ref for diff scoping")
	cmd.Flags().BoolVar(&fullScan, "full-scan", false, "ignore diff scoping")
	cmd.Flags().StringVar(&format, "format", "", "output: markdown|json|sarif (default: config or markdown)")
	cmd.Flags().StringVar(&sarifOutput, "sarif-output", "", "also write normalized SARIF to this file")
	cmd.Flags().StringVar(&outputPath, "output", "", "write primary report to this file instead of stdout")
	cmd.Flags().StringVar(&failOn, "fail-on", "", "severity threshold for exit 1 (default: config or high)")
	cmd.Flags().StringVar(&scannerSel, "scanners", "", "comma-separated scanner selection (default: all enabled)")
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "show scanner details (stderr, per-runner timing)")
	cmd.Flags().StringVar(&publishProvider, "publish", "", "publish report to a git provider: auto|github|gitlab|none (default: auto-detect in CI)")
	cmd.Flags().StringVar(&token, "token", "", "provider token (default: GITHUB_TOKEN/GITLAB_TOKEN env)")
	cmd.Flags().StringVar(&repoSlug, "repo", "", "repository slug — GitHub owner/name or GitLab namespace/project (default: CI environment)")
	cmd.Flags().IntVar(&prNumber, "pr", 0, "pull/merge request number (default: CI environment)")
	cmd.Flags().StringVar(&commentMode, "comment-mode", "update", "sticky comment mode: create (if missing)|update|replace")
	cmd.Flags().StringVar(&uploadSARIFMode, "upload-sarif", "", "upload normalized SARIF to GitHub code scanning: auto|never|always (default: config or auto; GitHub only)")
	cmd.Flags().BoolVar(&annotationsEnabled, "annotations", true, "post batched inline review comments for findings on diff lines (GitHub only)")
	cmd.Flags().StringVar(&checkName, "check-name", "", "publish a commit status with this context/name")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the comment body instead of posting it")
	cmd.Flags().StringVar(&apiKeyEnv, "api-key-env", "", "env var holding the LLM API key (AI layer; overrides llm.api_key_env)")
	cmd.Flags().IntVar(&maxLLMCalls, "max-llm-calls", 0, "cap total LLM calls this scan (AI layer; overrides llm.max_calls)")
	cmd.Flags().IntVar(&maxLLMTokens, "max-llm-tokens", 0, "cap total LLM tokens this scan (AI layer; overrides llm.max_total_tokens)")
	cmd.Flags().BoolVar(&aiReview, "ai-review", false, "run the AI review agent over the diff (requires --base and llm: config)")
	cmd.Flags().StringVar(&skillsSel, "skills", "", "AI review personas, comma-separated (default: all — security,performance,correctness,style)")
	cmd.Flags().StringVar(&triageMode, "triage", "auto", "AI report reviewer: auto (on when llm: configured)|on|off")
	cmd.Flags().BoolVar(&showDropped, "show-dropped", false, "include AI-triaged (dropped) findings in the report audit view")
	cmd.Flags().StringVar(&baselinePath, "baseline", "", "baseline file for new/existing/fixed deltas (env: CODETECTIVE_BASELINE)")
	cmd.Flags().StringVar(&baselineRef, "baseline-ref", "", "read baseline from a git ref instead of the working tree (e.g. origin/main)")
	cmd.Flags().BoolVar(&updateBaseline, "update-baseline", false, "write the updated baseline after scanning (requires --baseline)")
	cmd.Flags().BoolVar(&reTriage, "re-triage", false, "ignore triage verdicts remembered in the baseline")
	cmd.Flags().StringVar(&failOnScope, "fail-on-scope", "", "fail_on applies to new findings only (new) or all (all); default: new with --baseline, all without")
	return cmd
}

type outputMeta struct {
	Scope       string
	Base        string
	Head        string
	RepoRoot    string
	SARIFOutput string
	Narrative   string // AI triage "what matters" (empty when off)
	ShowDropped bool   // --show-dropped audit view
	Baseline    *baseline.Delta
}

// rulesetV is resolved once per process — rules/VERSION next to the
// packaged ruleset (or the repo's rules/ in dev).
var rulesetV = sync.OnceValue(rulesetVersion)

func writeOutput(merged []model.Finding, cfg *config.Config, meta outputMeta) error {
	format := cfg.Report.Format
	if format == "" {
		format = "markdown"
	}
	var out *os.File = os.Stdout
	if cfg.Report.Output != "" {
		f, err := os.Create(cfg.Report.Output)
		if err != nil {
			return fmt.Errorf("report output: %w", err)
		}
		defer f.Close()
		out = f
	}
	var writeErr error
	switch format {
	case "json":
		writeErr = printJSON(out, merged)
	case "sarif":
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		writeErr = enc.Encode(report.SARIFDocument(model.VisibleFindings(merged), version, rulesetVersion()))
	default:
		fmt.Fprint(out, renderMarkdown(merged, meta))
	}
	if writeErr != nil {
		return writeErr
	}
	if meta.SARIFOutput != "" && !(format == "sarif" && cfg.Report.Output == meta.SARIFOutput) {
		if err := writeSARIFFile(meta.SARIFOutput, model.VisibleFindings(merged)); err != nil {
			return err
		}
	}
	return nil
}

func writeSARIFFile(path string, findings []model.Finding) error {
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("sarif output: %w", err)
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(report.SARIFDocument(findings, version, rulesetVersion())); err != nil {
		return fmt.Errorf("sarif output: %w", err)
	}
	return nil
}

func renderMarkdown(merged []model.Finding, meta outputMeta) string {
	target := filepath.Base(meta.RepoRoot)
	if meta.Scope == "added" && meta.Base != "" {
		target = meta.Base + "…" + meta.Head
	}
	return report.Markdown(merged, report.Meta{Target: target, Scope: meta.Scope, Narrative: meta.Narrative, ShowDropped: meta.ShowDropped, Baseline: meta.Baseline, RulesetVersion: rulesetV()})
}

// writeOutputAndPublish renders the primary output (all findings —
// markdown partitions verdicts, JSON keeps verdict fields) and publishes
// using only the visible set for comment/SARIF/annotations.
func writeOutputAndPublish(ctx context.Context, merged, visible []model.Finding, cfg *config.Config, meta outputMeta, publishOpts *publish.Options, diffMap diff.Map) error {
	if err := writeOutput(merged, cfg, meta); err != nil {
		return err
	}
	if publishOpts == nil {
		return nil
	}
	providerName := publish.FirstNonEmpty(publishOpts.Provider, "github")
	prov, err := registry.Lookup(providerName)
	if err != nil {
		return err
	}
	client, err := prov.NewClient(publishOpts.Target, publishOpts.APIBaseURL, publishOpts.Version)
	if err != nil {
		return err
	}

	// GitLab's code-quality widget consumes a JSON artifact, not an API
	// upload. Write it before the comment call so a permission failure
	// can't skip it; CI picks it up via artifacts:reports:codequality.
	if providerName == "gitlab" && !publishOpts.DryRun {
		reportPath := filepath.Join(meta.RepoRoot, gitlab.CodeQualityFileName)
		if err := gitlab.WriteCodeQualityReport(visible, reportPath, version); err != nil {
			fmt.Fprintf(os.Stderr, "⚠ gitlab code quality report not written: %v\n", err)
		} else {
			fmt.Fprintf(os.Stderr, "▸ gitlab code quality report: %s\n", reportPath)
		}
	}

	result, err := client.StickyComment(ctx, renderMarkdown(merged, meta), *publishOpts)
	if err != nil {
		var permErr *publish.PermissionError
		if errors.As(err, &permErr) {
			fmt.Fprintf(os.Stderr, "⚠ %s publish skipped: insufficient token permissions (common for forked PRs): %v\n", providerName, permErr.Err)
			return nil
		}
		return fmt.Errorf("publish %s: %w", providerName, err)
	}
	if result.DryRun {
		fmt.Fprintf(os.Stdout, "\n--- %s comment dry run ---\n%s--- end %s comment ---\n", providerName, result.Body, providerName)
		return nil
	}
	where := result.URL
	if where == "" {
		where = fmt.Sprintf("comment %d", result.CommentID)
	}
	fmt.Fprintf(os.Stderr, "▸ %s comment %s: %s\n", providerName, result.Action, where)

	caps := client.Capabilities()
	sarifUploaded := false
	if caps.SARIFUpload && cfg.Publish.SARIFUpload != "never" {
		sarifJSON, err := json.Marshal(report.SARIFDocument(visible, version, rulesetVersion()))
		if err != nil {
			return fmt.Errorf("sarif upload render: %w", err)
		}
		upload, err := ghpublish.UploadSARIF(ctx, sarifJSON, ghpublish.SARIFUploadOptions{
			Target:     publishOpts.Target,
			Mode:       cfg.Publish.SARIFUpload,
			Version:    version,
			APIBaseURL: publishOpts.APIBaseURL,
			StartedAt:  time.Now().UTC(),
		})
		switch {
		case err != nil:
			fmt.Fprintf(os.Stderr, "⚠ sarif upload skipped: %v\n", err)
		case upload.Skipped:
			fmt.Fprintf(os.Stderr, "▸ sarif upload skipped: %s\n", upload.Reason)
		case upload.Uploaded:
			sarifUploaded = true
			fmt.Fprintf(os.Stderr, "▸ sarif uploaded to code scanning: %s\n", upload.ID)
		}
	}

	// Code scanning already renders uploaded SARIF inline. Batch review
	// comments are the fallback path for repos/modes without a successful
	// upload; otherwise every finding would be duplicated on public repos.
	if cfg.Publish.Annotations && caps.Annotations && !sarifUploaded {
		switch providerName {
		case "github":
			review, err := annotations.PublishReview(ctx, visible, diffMap, annotations.Options{
				Target:     publishOpts.Target,
				Version:    version,
				APIBaseURL: publishOpts.APIBaseURL,
			})
			if err != nil {
				fmt.Fprintf(os.Stderr, "⚠ inline annotations skipped: %v\n", err)
			} else if review.Posted > 0 {
				fmt.Fprintf(os.Stderr, "▸ inline annotations: %d posted, %d remained in summary\n", review.Posted, review.Skipped)
			}
		case "gitlab":
			if dp, ok := client.(gitlab.DiscussionPublisher); ok {
				res, err := dp.PublishDiscussions(ctx, visible, diffMap, version)
				if err != nil {
					fmt.Fprintf(os.Stderr, "⚠ gitlab diff notes skipped: %v\n", err)
				} else if res.Posted > 0 {
					fmt.Fprintf(os.Stderr, "▸ gitlab diff notes: %d posted, %d remained in summary\n", res.Posted, res.Skipped)
				}
			}
		}
	}
	return nil
}

func resolveCommitSHA(repoRoot, head string) string {
	if head == "" {
		head = "HEAD"
	}
	out, err := exec.Command("git", "-C", repoRoot, "rev-parse", head).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// shortHash truncates a prompt/content hash for warning display.
func shortHash(s string) string {
	if len(s) > 12 {
		return s[:12] + "…"
	}
	return s
}

func installScannersCmd() *cobra.Command {
	var scannerSel string
	cmd := &cobra.Command{
		Use:   "install-scanners",
		Short: "Download pinned scanner binaries into the local cache",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			sel, err := runners.Select(scannerSel, map[string]bool{})
			if err != nil {
				return err
			}
			if len(sel) == 0 {
				return fmt.Errorf("no scanners selected")
			}
			if err := runners.Install(cmd.Context(), sel); err != nil {
				return err
			}
			names := make([]string, 0, len(sel))
			for _, runner := range sel {
				names = append(names, runner.Name())
			}
			fmt.Fprintf(os.Stderr, "▸ scanner binaries ready: %s\n", strings.Join(names, ", "))
			return nil
		},
	}
	cmd.Flags().StringVar(&scannerSel, "scanners", "", "comma-separated scanner selection (default: all)")
	return cmd
}

func scannersCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list-scanners [path]",
		Short: "List scanners with detected/enabled state and versions",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			repoRoot := "."
			if len(args) == 1 {
				repoRoot = args[0]
			}
			cfg, err := config.Load(repoRoot)
			if err != nil {
				return err
			}
			disabled := cfg.DisabledSet()
			fmt.Printf("%-10s %-10s %-9s %s\n", "SCANNER", "DETECTED", "ENABLED", "VERSION")
			for _, r := range runners.All() {
				ok, reason := r.Detect(repoRoot)
				detected := "yes"
				if !ok {
					detected = "no (" + reason + ")"
				}
				enabled := "yes"
				if disabled[r.Name()] {
					enabled = "no"
				}
				v := r.Version()
				if v == "" {
					v = "binary not found"
				}
				fmt.Printf("%-10s %-10s %-9s %s\n", r.Name(), detected, enabled, v)
			}
			return nil
		},
	}
}

func initCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init [path]",
		Short: "Write a starter codetective.yaml",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := "."
			if len(args) == 1 {
				dir = args[0]
			}
			path := filepath.Join(dir, config.FileName)
			if _, err := os.Stat(path); err == nil {
				return fmt.Errorf("%s already exists — refusing to overwrite", path)
			}
			content := config.Starter
			if isInteractive() {
				content = renderConfig(runWizard(os.Stdin, os.Stdout))
			} else {
				fmt.Println("non-interactive stdin — writing annotated defaults")
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				return err
			}
			fmt.Println("wrote", path)
			fmt.Println("next: codetective scan")
			return nil
		},
	}
}

func versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Println("codetective", version)
		},
	}
}

// findRulesDirs collects ruleset dirs in precedence order:
// repo-local rules/ (user custom rules), next to the executable
// (release packaging), then cwd (dev convenience). Multiple dirs are
// additive — opengrep accepts repeated --config flags.
func findRulesDirs(repoRoot string) ([]string, error) {
	candidates := []string{filepath.Join(repoRoot, "rules")}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "rules"))
	}
	candidates = append(candidates, "rules")
	seen := map[string]bool{}
	var found []string
	for _, c := range candidates {
		abs, err := filepath.Abs(c)
		if err != nil || seen[abs] {
			continue
		}
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			seen[abs] = true
			found = append(found, abs)
		}
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("ruleset dir not found (looked in: %v)", candidates)
	}
	return found, nil
}

// rulesetVersion reads rules/VERSION from the same candidate locations
// as findRulesDirs (exe-adjacent first — the packaged ruleset is the one
// we version; repo-local rules are user additions). "" → "unknown".
func rulesetVersion() string {
	candidates := []string{}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "rules", "VERSION"))
	}
	candidates = append(candidates, "rules/VERSION")
	for _, c := range candidates {
		if raw, err := os.ReadFile(c); err == nil {
			if v := strings.TrimSpace(string(raw)); v != "" {
				return v
			}
		}
	}
	return "unknown"
}

func printJSON(out *os.File, findings []model.Finding) error {
	if findings == nil {
		findings = []model.Finding{}
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(findings)
}
