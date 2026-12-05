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
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Eng-Elias/codetective/internal/config"
	"github.com/Eng-Elias/codetective/internal/diff"
	"github.com/Eng-Elias/codetective/internal/model"
	"github.com/Eng-Elias/codetective/internal/publish/annotations"
	ghpublish "github.com/Eng-Elias/codetective/internal/publish/github"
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
	root.AddCommand(scanCmd(), initCmd(), versionCmd(), scannersCmd(), installScannersCmd(), llmCmd())
	return root
}

func scanCmd() *cobra.Command {
	var base, head, format, scannerSel, failOn, sarifOutput, outputPath string
	var publishProvider, token, repoSlug, commentMode, uploadSARIFMode, checkName string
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
			cfg, err := config.Load(repoRoot)
			if err != nil {
				return fmt.Errorf("config: %w", err)
			}
			cfg.ApplyEnv()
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
			// AI-layer flag overrides (consumed by the v0.4 agents).
			if cmd.Flags().Changed("api-key-env") {
				cfg.LLM.APIKeyEnv = apiKeyEnv
			}
			if cmd.Flags().Changed("max-llm-calls") {
				cfg.LLM.MaxCalls = maxLLMCalls
			}
			if cmd.Flags().Changed("max-llm-tokens") {
				cfg.LLM.MaxTotalTokens = maxLLMTokens
			}
			for _, w := range cfg.Warnings {
				fmt.Fprintf(os.Stderr, "⚠ %s\n", w)
			}
			if err := cfg.ValidateFailOn(); err != nil {
				return err
			}
			if err := cfg.ValidatePublish(); err != nil {
				return err
			}
			if err := cfg.ValidateLLM(); err != nil {
				return err
			}
			if aiReview {
				if base == "" {
					return fmt.Errorf("--ai-review reviews the PR diff — pass --base <ref> (or set it in CI)")
				}
				if fullScan {
					return fmt.Errorf("--ai-review is diff-scoped and incompatible with --full-scan")
				}
			}
			switch triageMode {
			case "auto", "on", "off":
			default:
				return fmt.Errorf("--triage %q invalid — use auto|on|off", triageMode)
			}
			triageOn := triageMode == "on" || (triageMode == "auto" && cfg.LLM.Enabled())
			if triageMode == "on" && !cfg.LLM.Enabled() {
				return fmt.Errorf("--triage on needs the llm: config block — run 'codetective llm doctor'")
			}

			if publishProvider != "" && publishProvider != "github" {
				return fmt.Errorf("publish provider %q invalid — use github", publishProvider)
			}
			switch commentMode {
			case "create", "update", "replace":
			default:
				return fmt.Errorf("comment mode %q invalid — use create|update|replace", commentMode)
			}

			var githubTarget *ghpublish.Target
			if publishProvider != "" || checkName != "" {
				target, err := ghpublish.ResolveTarget(repoSlug, prNumber, token)
				if err != nil && !dryRun {
					return err
				}
				if target.CommitSHA == "" {
					target.CommitSHA = resolveCommitSHA(repoRoot, head)
				}
				githubTarget = &target
			}

			var publishOpts *ghpublish.Options
			if publishProvider != "" {
				publishOpts = &ghpublish.Options{
					Target:  *githubTarget,
					Mode:    commentMode,
					DryRun:  dryRun,
					Version: version,
				}
			}

			publishCheck := func(findings []model.Finding) {
				if checkName == "" || dryRun || githubTarget == nil {
					return
				}
				state := "success"
				description := fmt.Sprintf("%d finding(s); below fail_on=%s", len(findings), cfg.Thresholds.FailOn)
				if cfg.ShouldFail(findings) {
					state = "failure"
					description = fmt.Sprintf("%d finding(s) at or above fail_on=%s", len(findings), cfg.Thresholds.FailOn)
				}
				if err := ghpublish.PublishStatus(cmd.Context(), ghpublish.StatusOptions{
					Target:      *githubTarget,
					Name:        checkName,
					State:       state,
					Description: description,
					TargetURL:   actionsRunURL(),
					Version:     version,
				}); err != nil {
					fmt.Fprintf(os.Stderr, "⚠ commit status %q not published: %v\n", checkName, err)
				}
			}

			sel, err := runners.Select(scannerSel, cfg.DisabledSet())
			if err != nil {
				return err
			}
			if len(sel) == 0 {
				return fmt.Errorf("no scanners enabled")
			}

			rulesDirs, err := findRulesDirs(repoRoot)
			if err != nil {
				return err
			}

			// diff scoping: --base triggers it unless --full-scan
			var diffMap diff.Map
			var changedFiles []string
			if base != "" && !fullScan {
				diffMap, err = diff.ChangedLines(repoRoot, base, head)
				if err != nil {
					return err // infra error — exit 2
				}
				changedFiles = diffMap.Files()
				if len(changedFiles) == 0 {
					fmt.Fprintln(os.Stderr, "no changes in diff — nothing to scan")
					if err := writeOutputAndPublish(cmd.Context(), nil, nil, cfg, outputMeta{Scope: "added", Base: base, Head: head, RepoRoot: repoRoot, SARIFOutput: sarifOutput}, publishOpts, diffMap); err != nil {
						return err
					}
					publishCheck(nil)
					return nil
				}
				if verbose {
					fmt.Fprintf(os.Stderr, "▸ diff scope: %d file(s) changed\n", len(changedFiles))
				}
			}

			names := make([]string, 0, len(sel))
			for _, r := range sel {
				names = append(names, r.Name())
			}
			if verbose {
				fmt.Fprintf(os.Stderr, "▸ running %d scanner(s) in parallel: %s\n", len(sel), strings.Join(names, ", "))
			}
			outcomes := runners.RunAll(cmd.Context(), sel, runners.RunOpts{
				RepoRoot:     repoRoot,
				RulesDirs:    rulesDirs,
				TimeoutSec:   cfg.Scanners.TimeoutSec,
				ChangedFiles: changedFiles,
				ScannerArgs:  cfg.Scanners.Args,
			})

			findings, warnings, ranOK, failed := runners.Summarize(outcomes)
			for _, w := range warnings {
				fmt.Fprintf(os.Stderr, "⚠ %s\n", w)
			}
			if verbose {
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
				return fmt.Errorf("all scanners failed")
			}

			merged := model.Dedupe(findings)
			merged = cfg.FilterPaths(merged)

			// diff filter: keep only findings inside the diff
			if diffMap != nil {
				before := len(merged)
				merged = diff.FilterFindings(merged, diffMap, cfg.Diff.ContextLines)
				if verbose {
					fmt.Fprintf(os.Stderr, "▸ diff filter: %d → %d findings (context_lines=%d)\n",
						before, len(merged), cfg.Diff.ContextLines)
				}
			}

			// AI review agent: diff-aware findings from the llm: config
			if aiReview {
				aiRes, err := runAIReview(cmd.Context(), cfg, repoRoot, base, head, diffMap, skillsSel, verbose)
				if err != nil {
					return err
				}
				aiFindings := cfg.FilterPaths(aiRes.Findings)
				merged = model.Dedupe(append(merged, aiFindings...))
				if diffMap != nil {
					merged = diff.FilterFindings(merged, diffMap, cfg.Diff.ContextLines)
				}
				if verbose {
					fmt.Fprintf(os.Stderr, "▸ %s\n", aiRes.String())
					for _, w := range aiRes.Warnings {
						fmt.Fprintf(os.Stderr, "⚠ %s\n", w)
					}
				}
			}

			// AI triage: verdicts on the full merged set (scanner + AI
			// review). Dropped findings stay in JSON/--show-dropped but
			// leave report, comment, SARIF, and the exit-code decision.
			var triageNarrative string
			if triageOn {
				tres, err := runTriage(cmd.Context(), cfg, repoRoot, merged, verbose)
				if err != nil {
					return err
				}
				merged = tres.Findings
				triageNarrative = tres.Narrative
				if verbose {
					fmt.Fprintf(os.Stderr, "▸ triage: %d/%d batches ok, %d unreviewed, narrative=%v\n",
						tres.Completed, tres.Batches, tres.Unreviewed, triageNarrative != "")
					for _, w := range tres.Warnings {
						fmt.Fprintf(os.Stderr, "⚠ %s\n", w)
					}
				}
			}
			visible := model.VisibleFindings(merged)

			scope := "full"
			if diffMap != nil {
				scope = "added"
			}
			if err := writeOutputAndPublish(cmd.Context(), merged, visible, cfg, outputMeta{Scope: scope, Base: base, Head: head, RepoRoot: repoRoot, SARIFOutput: sarifOutput, Narrative: triageNarrative, ShowDropped: showDropped}, publishOpts, diffMap); err != nil {
				return err
			}

			shouldFail := cfg.ShouldFail(visible)
			publishCheck(visible)

			// exit codes: 0 clean/below threshold, 1 findings >= fail_on
			if shouldFail {
				return &exitError{
					code: 1,
					msg:  fmt.Sprintf("codetective: %d finding(s) at or above fail_on=%s", len(visible), cfg.Thresholds.FailOn),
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
	cmd.Flags().StringVar(&publishProvider, "publish", "", "publish report to a git provider: github")
	cmd.Flags().StringVar(&token, "token", "", "GitHub token (default: GITHUB_TOKEN env)")
	cmd.Flags().StringVar(&repoSlug, "repo", "", "GitHub repository owner/name (default: CI environment)")
	cmd.Flags().IntVar(&prNumber, "pr", 0, "pull request number (default: CI environment)")
	cmd.Flags().StringVar(&commentMode, "comment-mode", "update", "sticky comment mode: create (if missing)|update|replace")
	cmd.Flags().StringVar(&uploadSARIFMode, "upload-sarif", "", "upload normalized SARIF to GitHub code scanning: auto|never|always (default: config or auto)")
	cmd.Flags().BoolVar(&annotationsEnabled, "annotations", true, "post batched inline review comments for findings on diff lines")
	cmd.Flags().StringVar(&checkName, "check-name", "", "publish a GitHub commit status with this context/name")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the GitHub comment body instead of posting it")
	cmd.Flags().StringVar(&apiKeyEnv, "api-key-env", "", "env var holding the LLM API key (AI layer; overrides llm.api_key_env)")
	cmd.Flags().IntVar(&maxLLMCalls, "max-llm-calls", 0, "cap total LLM calls this scan (AI layer; overrides llm.max_calls)")
	cmd.Flags().IntVar(&maxLLMTokens, "max-llm-tokens", 0, "cap total LLM tokens this scan (AI layer; overrides llm.max_total_tokens)")
	cmd.Flags().BoolVar(&aiReview, "ai-review", false, "run the AI review agent over the diff (requires --base and llm: config)")
	cmd.Flags().StringVar(&skillsSel, "skills", "", "AI review personas, comma-separated (default: all — security,performance,correctness,style)")
	cmd.Flags().StringVar(&triageMode, "triage", "auto", "AI report reviewer: auto (on when llm: configured)|on|off")
	cmd.Flags().BoolVar(&showDropped, "show-dropped", false, "include AI-triaged (dropped) findings in the report audit view")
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
}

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
		writeErr = enc.Encode(report.SARIFDocument(model.VisibleFindings(merged), version))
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
	if err := enc.Encode(report.SARIFDocument(findings, version)); err != nil {
		return fmt.Errorf("sarif output: %w", err)
	}
	return nil
}

func renderMarkdown(merged []model.Finding, meta outputMeta) string {
	target := filepath.Base(meta.RepoRoot)
	if meta.Scope == "added" && meta.Base != "" {
		target = meta.Base + "…" + meta.Head
	}
	return report.Markdown(merged, report.Meta{Target: target, Scope: meta.Scope, Narrative: meta.Narrative, ShowDropped: meta.ShowDropped})
}

// writeOutputAndPublish renders the primary output (all findings —
// markdown partitions verdicts, JSON keeps verdict fields) and publishes
// using only the visible set for comment/SARIF/annotations.
func writeOutputAndPublish(ctx context.Context, merged, visible []model.Finding, cfg *config.Config, meta outputMeta, publishOpts *ghpublish.Options, diffMap diff.Map) error {
	if err := writeOutput(merged, cfg, meta); err != nil {
		return err
	}
	if publishOpts == nil {
		return nil
	}
	result, err := ghpublish.PublishComment(ctx, renderMarkdown(merged, meta), *publishOpts)
	if err != nil {
		var permErr *ghpublish.PermissionError
		if errors.As(err, &permErr) {
			fmt.Fprintf(os.Stderr, "⚠ github publish skipped: insufficient token permissions (common for forked PRs): %v\n", permErr.Err)
			return nil
		}
		return fmt.Errorf("publish github: %w", err)
	}
	if result.DryRun {
		fmt.Fprintf(os.Stdout, "\n--- github comment dry run ---\n%s--- end github comment ---\n", result.Body)
		return nil
	}
	where := result.URL
	if where == "" {
		where = fmt.Sprintf("comment %d", result.CommentID)
	}
	fmt.Fprintf(os.Stderr, "▸ github comment %s: %s\n", result.Action, where)

	sarifUploaded := false
	if cfg.Publish.SARIFUpload != "never" {
		sarifJSON, err := json.Marshal(report.SARIFDocument(visible, version))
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
	if cfg.Publish.Annotations && !sarifUploaded {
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
	}
	return nil
}

func actionsRunURL() string {
	server := firstNonEmptyEnv("GITHUB_SERVER_URL", "https://github.com")
	repo := os.Getenv("GITHUB_REPOSITORY")
	runID := os.Getenv("GITHUB_RUN_ID")
	if repo == "" || runID == "" {
		return ""
	}
	return strings.TrimRight(server, "/") + "/" + repo + "/actions/runs/" + runID
}

func firstNonEmptyEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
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

func printJSON(out *os.File, findings []model.Finding) error {
	if findings == nil {
		findings = []model.Finding{}
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(findings)
}
