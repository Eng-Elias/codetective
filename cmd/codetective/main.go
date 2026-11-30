package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Eng-Elias/codetective/internal/config"
	"github.com/Eng-Elias/codetective/internal/model"
	"github.com/Eng-Elias/codetective/internal/runners"
)

var version = "dev"

func main() {
	if err := rootCmd().Execute(); err != nil {
		os.Exit(2)
	}
}

func rootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "codetective",
		Short: "Open-source AI code review — scanners + agents, one report",
	}
	root.AddCommand(scanCmd(), initCmd(), versionCmd(), scannersCmd())
	return root
}

func scanCmd() *cobra.Command {
	var base, head, format, scannerSel string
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
			_ = base
			_ = head
			_ = fullScan // diff scoping lands in round 5

			absRoot, err := filepath.Abs(repoRoot)
			if err != nil {
				return err
			}
			repoRoot = absRoot

			cfg, err := config.Load(repoRoot)
			if err != nil {
				return fmt.Errorf("config: %w", err)
			}
			sel, err := runners.Select(scannerSel, cfg.DisabledSet())
			if err != nil {
				return err
			}

			rulesDir, err := findRulesDir(repoRoot)
			if err != nil {
				return err
			}
			if abs, err := filepath.Abs(rulesDir); err == nil {
				rulesDir = abs
			}

			names := make([]string, 0, len(sel))
			for _, r := range sel {
				names = append(names, r.Name())
			}
			if verbose {
				fmt.Fprintf(os.Stderr, "▸ running %d scanner(s) in parallel: %s\n", len(sel), strings.Join(names, ", "))
			}
			outcomes := runners.RunAll(context.Background(), sel, runners.RunOpts{
				RepoRoot:   repoRoot,
				RulesDir:   rulesDir,
				TimeoutSec: cfg.Scanners.TimeoutSec,
			}, repoRoot)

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
			// all-fail = infra error, exit 2 (cobra error path)
			if ranOK == 0 && failed > 0 {
				return fmt.Errorf("all scanners failed")
			}

			merged := model.Dedupe(findings)
			if verbose && len(merged) != len(findings) {
				fmt.Fprintf(os.Stderr, "  dedup: %d raw → %d merged\n", len(findings), len(merged))
			}

			switch format {
			case "json":
				return printJSON(merged)
			default:
				printFindingsTable(merged)
			}
			// exit codes land in round 5; always 0 for now
			return nil
		},
	}
	cmd.Flags().StringVar(&base, "base", "", "base ref for diff scoping")
	cmd.Flags().StringVar(&head, "head", "HEAD", "head ref for diff scoping")
	cmd.Flags().BoolVar(&fullScan, "full-scan", false, "ignore diff scoping")
	cmd.Flags().StringVar(&format, "format", "markdown", "output: markdown|json|sarif")
	cmd.Flags().StringVar(&scannerSel, "scanners", "", "comma-separated scanner selection (default: all enabled)")
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "show scanner details (stderr, per-runner timing)")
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
		Use:   "init",
		Short: "Write a starter codetective.yaml",
		RunE: func(cmd *cobra.Command, args []string) error {
			// TODO(v0.2 r5): write annotated starter config / TUI wizard
			fmt.Fprintln(os.Stderr, "init not implemented yet (v0.2 scaffold)")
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

// findRulesDir locates our ruleset: repo-local rules/ first, then next
// to the executable (release packaging).
func findRulesDir(repoRoot string) (string, error) {
	candidates := []string{"rules"}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates,
			filepath.Join(filepath.Dir(exe), "rules"),
		)
	}
	// repoRoot itself may hold rules/ when scanning a foreign repo in dev
	candidates = append([]string{filepath.Join(repoRoot, "rules")}, candidates...)
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			return c, nil
		}
	}
	return "", fmt.Errorf("ruleset dir not found (looked in: %v)", candidates)
}

func printFindingsTable(findings []model.Finding) {
	// summary counts by category x severity — always printed
	counts := map[model.Category]map[model.Severity]int{}
	for _, f := range findings {
		if counts[f.Category] == nil {
			counts[f.Category] = map[model.Severity]int{}
		}
		counts[f.Category][f.Severity]++
	}
	if len(findings) > 0 {
		fmt.Printf("%-13s %8s %5s %7s %4s\n", "CATEGORY", "CRITICAL", "HIGH", "MEDIUM", "LOW")
		for _, cat := range []model.Category{model.CategorySecurity, model.CategorySecrets, model.CategoryDeps, model.CategoryIaC, model.CategoryCI, model.CategoryPerformance, model.CategoryQuality} {
			c, ok := counts[cat]
			if !ok {
				continue
			}
			fmt.Printf("%-13s %8d %5d %7d %4d\n", cat,
				c[model.SeverityCritical], c[model.SeverityHigh], c[model.SeverityMedium], c[model.SeverityLow])
		}
		fmt.Println()
	}

	if len(findings) == 0 {
		fmt.Println("no findings")
		return
	}
	fmt.Printf("%-9s %-45s %s\n", "SEVERITY", "RULE", "LOCATION")
	for _, f := range findings {
		loc := fmt.Sprintf("%s:%d", f.Path, f.Line)
		rule := strings.Join(f.RuleIDs, ",")
		if len(rule) > 45 {
			rule = rule[:42] + "..."
		}
		fmt.Printf("%-9s %-45s %s\n", f.Severity, rule, loc)
	}
	fmt.Printf("\n%d findings\n", len(findings))
}

func printJSON(findings []model.Finding) error {
	if findings == nil {
		findings = []model.Finding{}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(findings)
}
