package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/Eng-Elias/codetective/internal/config"
	"github.com/Eng-Elias/codetective/internal/diff"
	"github.com/Eng-Elias/codetective/internal/model"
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
	root.AddCommand(scanCmd(), initCmd(), versionCmd(), scannersCmd())
	return root
}

func scanCmd() *cobra.Command {
	var base, head, format, scannerSel, failOn string
	var fullScan, verbose bool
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
			if err := cfg.ValidateFailOn(); err != nil {
				return err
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
					return writeOutput(nil, cfg, outputMeta{Scope: "added", Base: base, Head: head, RepoRoot: repoRoot})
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

			scope := "full"
			if diffMap != nil {
				scope = "added"
			}
			if err := writeOutput(merged, cfg, outputMeta{Scope: scope, Base: base, Head: head, RepoRoot: repoRoot}); err != nil {
				return err
			}

			// exit codes: 0 clean/below threshold, 1 findings >= fail_on
			if cfg.ShouldFail(merged) {
				return &exitError{
					code: 1,
					msg:  fmt.Sprintf("codetective: %d finding(s) at or above fail_on=%s", len(merged), cfg.Thresholds.FailOn),
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&base, "base", "", "base ref for diff scoping")
	cmd.Flags().StringVar(&head, "head", "HEAD", "head ref for diff scoping")
	cmd.Flags().BoolVar(&fullScan, "full-scan", false, "ignore diff scoping")
	cmd.Flags().StringVar(&format, "format", "", "output: markdown|json|sarif (default: config or markdown)")
	cmd.Flags().StringVar(&failOn, "fail-on", "", "severity threshold for exit 1 (default: config or high)")
	cmd.Flags().StringVar(&scannerSel, "scanners", "", "comma-separated scanner selection (default: all enabled)")
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "show scanner details (stderr, per-runner timing)")
	return cmd
}

type outputMeta struct {
	Scope    string
	Base     string
	Head     string
	RepoRoot string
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
	switch format {
	case "json":
		return printJSON(out, merged)
	case "sarif":
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(report.SARIFDocument(merged, version))
	default:
		target := filepath.Base(meta.RepoRoot)
		if meta.Scope == "added" && meta.Base != "" {
			target = meta.Base + "…" + meta.Head
		}
		fmt.Fprint(out, report.Markdown(merged, report.Meta{Target: target, Scope: meta.Scope}))
		return nil
	}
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
