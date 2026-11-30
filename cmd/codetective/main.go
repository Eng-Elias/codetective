package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/Eng-Elias/codetective/internal/config"
	"github.com/Eng-Elias/codetective/internal/model"
	"github.com/Eng-Elias/codetective/internal/runners"
	"github.com/Eng-Elias/codetective/internal/sarif"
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
	var fullScan bool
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

			var findings []model.Finding
			var skipped []string
			for _, r := range sel {
				ok, reason := r.Detect(repoRoot)
				if !ok {
					skipped = append(skipped, fmt.Sprintf("%s (n/a: %s)", r.Name(), reason))
					continue
				}
				fmt.Fprintf(os.Stderr, "▸ %s scanning...\n", r.Name())
				sarifPath, err := r.Run(context.Background(), runners.RunOpts{
					RepoRoot:   repoRoot,
					RulesDir:   rulesDir,
					TimeoutSec: cfg.Scanners.TimeoutSec,
				})
				if errors.Is(err, runners.ErrUnavailable) {
					skipped = append(skipped, fmt.Sprintf("%s (%v)", r.Name(), err))
					continue
				}
				if err != nil {
					skipped = append(skipped, fmt.Sprintf("%s (error: %v)", r.Name(), err))
					continue
				}
				fs, err := sarif.ParseFile(sarifPath, r.Name(), repoRoot)
				if err != nil {
					return fmt.Errorf("parse %s output: %w", r.Name(), err)
				}
				findings = append(findings, fs...)
			}

			for _, s := range skipped {
				fmt.Fprintf(os.Stderr, "⚠ skipped: %s\n", s)
			}

			switch format {
			case "json":
				return printJSON(findings)
			default:
				printFindingsTable(findings)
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
	return cmd
}

func scannersCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list-scanners",
		Short: "List known scanners with detected/available state",
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, r := range runners.All() {
				v := r.Version()
				if v == "" {
					v = "not found"
				}
				fmt.Printf("%-12s %s\n", r.Name(), v)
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
	if len(findings) == 0 {
		fmt.Println("no findings")
		return
	}
	fmt.Printf("%-9s %-45s %s\n", "SEVERITY", "RULE", "LOCATION")
	for _, f := range findings {
		loc := fmt.Sprintf("%s:%d", f.Path, f.Line)
		rule := f.RuleID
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
