package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Eng-Elias/codetective/internal/config"
	"github.com/Eng-Elias/codetective/internal/model"
	"github.com/Eng-Elias/codetective/internal/patch"
)

// fixItem pairs a finding with the (possibly user-edited) diff to apply.
type fixItem struct {
	finding model.Finding
	diff    string
}

// fixResult is the outcome of attempting one accepted item.
type fixResult struct {
	item   fixItem
	status string // "applied" | "failed" | "dry-run"
	reason string
}

// fixCmd applies AI-suggested patches to the working tree. It mutates
// user code, so it is git-guarded (clean tree or --force, optional
// branch), dry-runnable, and verifies by re-scanning afterwards.
func fixCmd() *cobra.Command {
	var base, head, scannerSel, apiKeyEnv, skillsSel, triageMode, branchName string
	var maxLLMCalls, maxLLMTokens int
	var fullScan, verbose, aiReview, all, dryRun, force, noBranch, noVerify, allowRisky bool

	cmd := &cobra.Command{
		Use:   "fix [path]",
		Short: "Apply AI-suggested fixes to the working tree (interactive)",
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

			cfg, err := loadRepoConfig(repoRoot, apiKeyEnv, maxLLMCalls, maxLLMTokens, cmd.Flags().Changed)
			if err != nil {
				return err
			}
			if _, err := validateAIFlags(cfg, aiReview, fullScan, base, triageMode); err != nil {
				return err
			}

			// Git guard: fixes mutate the working tree — require a git
			// worktree and (by default) a clean one.
			inside, err := gitOut(repoRoot, "rev-parse", "--is-inside-work-tree")
			if err != nil || inside != "true" {
				return fmt.Errorf("codetective fix requires a git worktree")
			}
			status, err := gitOut(repoRoot, "status", "--porcelain")
			if err != nil {
				return fmt.Errorf("git status: %w", err)
			}
			if strings.TrimSpace(status) != "" && !force {
				return fmt.Errorf("working tree has uncommitted changes — commit or stash them, or pass --force to apply anyway")
			}

			res, err := collectFindings(cmd.Context(), cfg, collectOpts{
				RepoRoot: repoRoot, Base: base, Head: head, ScannerSel: scannerSel,
				FullScan: fullScan, Verbose: verbose, AIReview: aiReview,
				SkillsSel: skillsSel, TriageMode: triageMode,
				APIKeyEnv: apiKeyEnv, MaxLLMCalls: maxLLMCalls, MaxLLMTokens: maxLLMTokens,
			})
			if err != nil {
				return err
			}
			if res.EmptyDiff {
				fmt.Fprintln(os.Stderr, "no changes in diff — nothing to fix")
				return nil
			}

			// Candidate pool: visible findings carrying a patch. When the
			// llm: layer is configured AND trusted, gap-fill missing patches.
			pool := res.Visible
			if cfg.LLM.Enabled() {
				if ok, reason := llmEndpointTrusted(cfg); ok {
					fres, err := runFixSuggest(cmd.Context(), cfg, repoRoot, res.Visible, verbose)
					if err != nil {
						return err
					}
					if verbose {
						fmt.Fprintf(os.Stderr, "▸ fix-suggest: %d generated, %d already had, %d/%d batches ok\n",
							fres.Generated, fres.AlreadyHad, fres.Completed, fres.Batches)
						for _, w := range fres.Warnings {
							fmt.Fprintf(os.Stderr, "⚠ %s\n", w)
						}
					}
					// Model-generated diffs are untrusted text too —
					// redact secrets before they reach prompts/disk.
					model.SanitizeFindings(fres.Findings)
					pool = fres.Findings
				} else {
					fmt.Fprintf(os.Stderr, "⚠ %s — fix-suggest skipped\n", reason)
				}
			}

			var candidates []model.Finding
			for _, f := range pool {
				if f.SuggestedFix != nil && strings.TrimSpace(f.SuggestedFix.Diff) != "" {
					candidates = append(candidates, f)
				}
			}
			if len(candidates) == 0 {
				fmt.Fprintln(os.Stderr, "no fix suggestions available")
				if !cfg.LLM.Enabled() {
					fmt.Fprintln(os.Stderr, "hint: configure the llm: block (see 'codetective llm doctor') to generate patches")
				}
				return nil
			}

			interactive := stdinIsTTY()
			if !interactive && !all && !dryRun {
				return fmt.Errorf("%d fix suggestion(s) found but stdin is not a terminal — pass --all to apply all or --dry-run to preview", len(candidates))
			}

			accepted, aborted := promptForFixes(candidates, all || dryRun, dryRun, allowRisky)
			if aborted {
				fmt.Fprintln(os.Stderr, "aborted — no changes written")
				return nil
			}
			if len(accepted) == 0 {
				fmt.Fprintln(os.Stderr, "nothing to apply")
				return nil
			}

			// fix.test_cmd executes a repo-configured shell command —
			// consent explicitly: interactive prompt, or --force when
			// non-interactive. Never run it silently.
			runTestCmd := false
			if !dryRun && strings.TrimSpace(cfg.Fix.TestCmd) != "" {
				if stdinIsTTY() {
					fmt.Fprintf(os.Stderr, "\n▸ codetective.yaml sets fix.test_cmd: %s\n  run it after verification? [Y/n] ", cfg.Fix.TestCmd)
					line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
					runTestCmd = !strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "n")
				} else {
					runTestCmd = force
					if !runTestCmd {
						fmt.Fprintln(os.Stderr, "⚠ fix.test_cmd configured but stdin is not a terminal — pass --force to run repo-configured commands")
					}
				}
			}

			// Branch BEFORE writing: default creates codetective/fix-<ts>;
			// --branch names it, --no-branch stays put, --dry-run skips.
			if !dryRun && !noBranch {
				name := branchName
				if name == "" {
					name = "codetective/fix-" + time.Now().UTC().Format("20060102-150405")
				}
				if _, err := gitOut(repoRoot, "checkout", "-b", name); err != nil {
					return fmt.Errorf("create fix branch %q: %w (pass --no-branch to stay on the current branch)", name, err)
				}
				fmt.Fprintf(os.Stderr, "▸ on new branch %s\n", name)
			}

			results := applyFixes(repoRoot, accepted, dryRun)
			var applied []fixItem
			for _, r := range results {
				switch r.status {
				case "applied", "dry-run":
					applied = append(applied, r.item)
					verb := "✓ applied"
					if r.status == "dry-run" {
						verb = "✓ would apply"
					}
					fmt.Fprintf(os.Stderr, "%s %s:%d — %s\n", verb, r.item.finding.Path, r.item.finding.Line, firstLine(r.item.finding.SuggestedFix.Summary))
				case "failed":
					fmt.Fprintf(os.Stderr, "✗ %s:%d — %s\n", r.item.finding.Path, r.item.finding.Line, r.reason)
				}
			}
			if len(applied) == 0 {
				fmt.Fprintln(os.Stderr, "nothing applied")
				return nil
			}

			if dryRun {
				fmt.Fprintln(os.Stderr, "dry-run: no files written, verification skipped")
				return nil
			}
			return verifyFixes(cmd.Context(), cfg, repoRoot, base, head, scannerSel, fullScan, verbose, applied, noVerify, runTestCmd)
		},
	}
	cmd.Flags().StringVar(&base, "base", "", "base ref for diff scoping (same as scan)")
	cmd.Flags().StringVar(&head, "head", "HEAD", "head ref for diff scoping")
	cmd.Flags().BoolVar(&fullScan, "full-scan", false, "ignore diff scoping")
	cmd.Flags().StringVar(&scannerSel, "scanners", "", "comma-separated scanner selection (default: all enabled)")
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "show scanner/LLM details (stderr)")
	cmd.Flags().StringVar(&apiKeyEnv, "api-key-env", "", "env var holding the LLM API key (overrides llm.api_key_env)")
	cmd.Flags().IntVar(&maxLLMCalls, "max-llm-calls", 0, "cap total LLM calls (overrides llm.max_calls)")
	cmd.Flags().IntVar(&maxLLMTokens, "max-llm-tokens", 0, "cap total LLM tokens (overrides llm.max_total_tokens)")
	cmd.Flags().BoolVar(&aiReview, "ai-review", false, "run the AI review agent over the diff (requires --base and llm: config)")
	cmd.Flags().StringVar(&skillsSel, "skills", "", "AI review personas, comma-separated")
	cmd.Flags().StringVar(&triageMode, "triage", "auto", "AI report reviewer: auto|on|off")
	cmd.Flags().BoolVar(&all, "all", false, "apply every suggestion without prompting")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "preview patches and validation without writing files")
	cmd.Flags().BoolVar(&force, "force", false, "allow applying on a dirty working tree")
	cmd.Flags().BoolVar(&noBranch, "no-branch", false, "do not create a codetective/fix-* branch before applying")
	cmd.Flags().StringVar(&branchName, "branch", "", "branch name to create before applying (default: codetective/fix-<timestamp>)")
	cmd.Flags().BoolVar(&noVerify, "no-verify", false, "skip the re-scan verification pass")
	cmd.Flags().BoolVar(&allowRisky, "allow-risky", false, "apply suggestions that add risky constructs (eval/exec/shell/secrets)")
	return cmd
}

// --- git helpers ---

// gitOut runs a git command in repoRoot and returns trimmed stdout.
func gitOut(repoRoot string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", repoRoot}, args...)...)
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// stdinIsTTY reports whether stdin is an interactive terminal.
func stdinIsTTY() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// --- interactive selection ---

// promptForFixes walks candidates, showing each patch and asking
// apply/skip/edit/quit. autoAccept (--all or --dry-run) accepts every
// parseable candidate without prompting — except patches that add
// risky constructs (eval/exec/shell/secrets), which are skipped unless
// allowRisky. Interactive mode always shows the full diff so the user
// sees risky additions themselves.
func promptForFixes(candidates []model.Finding, autoAccept, dryRun, allowRisky bool) ([]fixItem, bool) {
	var accepted []fixItem
	var failedParse []model.Finding
	reader := bufio.NewReader(os.Stdin)

	for _, f := range candidates {
		fps, err := patch.ParseUnified(f.SuggestedFix.Diff)
		if err != nil || !patchForPath(fps, f.Path) {
			failedParse = append(failedParse, f)
			fmt.Fprintf(os.Stderr, "✗ %s:%d — fix does not parse or does not touch its file; skipped\n", f.Path, f.Line)
			continue
		}
		risky := patch.AddedRiskyConstructs(f.SuggestedFix.Diff)
		if len(risky) > 0 && autoAccept && !allowRisky {
			fmt.Fprintf(os.Stderr, "⚠ %s:%d — skipped: patch adds risky construct(s): %s (review interactively or pass --allow-risky)\n",
				f.Path, f.Line, strings.Join(risky, "; "))
			continue
		}
		if autoAccept {
			accepted = append(accepted, fixItem{finding: f, diff: f.SuggestedFix.Diff})
			continue
		}
		showFixPrompt(f, risky)
		for {
			fmt.Fprint(os.Stderr, "  [a]pply [s]kip [e]dit [q]uit? ")
			line, err := reader.ReadString('\n')
			if err != nil && len(strings.TrimSpace(line)) == 0 {
				return accepted, true // EOF/ctrl-d → abort, nothing written yet
			}
			switch strings.ToLower(strings.TrimSpace(line)) {
			case "a", "apply":
				accepted = append(accepted, fixItem{finding: f, diff: f.SuggestedFix.Diff})
				goto next
			case "s", "skip", "":
				goto next
			case "e", "edit":
				edited, err := editPatchDiff(f.SuggestedFix.Diff)
				if err != nil {
					fmt.Fprintf(os.Stderr, "  ⚠ edit failed: %v\n", err)
					continue
				}
				fps2, err2 := patch.ParseUnified(edited)
				if err2 != nil || !patchForPath(fps2, f.Path) {
					fmt.Fprintln(os.Stderr, "  ⚠ edited diff no longer parses or lost the file path — try again")
					continue
				}
				fi := f
				fi.SuggestedFix = &model.Fix{Diff: edited, Summary: f.SuggestedFix.Summary}
				accepted = append(accepted, fixItem{finding: fi, diff: edited})
				goto next
			case "q", "quit":
				return accepted, true
			default:
				fmt.Fprintln(os.Stderr, "  ? enter a, s, e, or q")
			}
		}
	next:
	}
	return accepted, false
}

// showFixPrompt prints one finding's patch for review, flagging any
// risky constructs the patch would add.
func showFixPrompt(f model.Finding, risky []string) {
	fmt.Fprintf(os.Stderr, "\n▸ [%s/%s] %s:%d — %s\n", strings.ToUpper(string(f.Severity)), f.Category, f.Path, f.Line, f.UserMessage())
	if s := firstLine(f.SuggestedFix.Summary); s != "" {
		fmt.Fprintf(os.Stderr, "  fix: %s\n", s)
	}
	for _, r := range risky {
		fmt.Fprintf(os.Stderr, "  ⚠ patch adds: %s\n", r)
	}
	lines := strings.Split(strings.TrimRight(f.SuggestedFix.Diff, "\n"), "\n")
	const maxShow = 40
	for i, l := range lines {
		if i >= maxShow {
			fmt.Fprintf(os.Stderr, "  … (%d more diff lines)\n", len(lines)-maxShow)
			break
		}
		fmt.Fprintf(os.Stderr, "  %s\n", l)
	}
}

// editPatchDiff opens the diff in $EDITOR for manual adjustment.
func editPatchDiff(diff string) (string, error) {
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = os.Getenv("VISUAL")
	}
	if editor == "" {
		editor = "vi"
	}
	fields := strings.Fields(editor)
	if len(fields) == 0 {
		return "", fmt.Errorf("no editor configured (set $EDITOR)")
	}
	tmp, err := os.CreateTemp("", "codetective-fix-*.diff")
	if err != nil {
		return "", err
	}
	path := tmp.Name()
	defer os.Remove(path)
	if _, err := tmp.WriteString(diff); err != nil {
		tmp.Close()
		return "", err
	}
	tmp.Close()
	args := append(append([]string{}, fields[1:]...), path)
	cmd := exec.Command(fields[0], args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("editor exited: %w", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// patchForPath reports whether any parsed patch targets wantPath.
func patchForPath(fps []patch.FilePatch, wantPath string) bool {
	for _, fp := range fps {
		if fp.Path() == wantPath {
			return true
		}
	}
	return false
}

// --- apply engine ---

// applyFixes writes accepted patches to the working tree, serialized
// per file. dryRun validates in memory without writing. Every hunk is
// content-matched at apply time — stale context fails loudly per item.
func applyFixes(repoRoot string, items []fixItem, dryRun bool) []fixResult {
	// Group by file, preserving candidate order within each file.
	byFile := map[string][]fixItem{}
	var fileOrder []string
	for _, it := range items {
		p := it.finding.Path
		if _, ok := byFile[p]; !ok {
			fileOrder = append(fileOrder, p)
		}
		byFile[p] = append(byFile[p], it)
	}
	sort.Strings(fileOrder)

	var results []fixResult
	for _, rel := range fileOrder {
		abs := filepath.Join(repoRoot, filepath.FromSlash(rel))
		data, err := os.ReadFile(abs)
		isNew := errors.Is(err, fs.ErrNotExist)
		if err != nil && !isNew {
			for _, it := range byFile[rel] {
				results = append(results, fixResult{item: it, status: "failed", reason: "cannot read file: " + err.Error()})
			}
			continue
		}
		var lines []string
		trailingNL := true
		if !isNew {
			lines = patch.SplitLines(data)
			trailingNL = patch.HasTrailingNewline(data)
		}
		fileChanged := false
		for _, it := range byFile[rel] {
			fps, err := patch.ParseUnified(it.diff)
			if err != nil {
				results = append(results, fixResult{item: it, status: "failed", reason: "unparseable diff: " + err.Error()})
				continue
			}
			var fp *patch.FilePatch
			for i := range fps {
				if fps[i].Path() == rel {
					fp = &fps[i]
					break
				}
			}
			if fp == nil {
				results = append(results, fixResult{item: it, status: "failed", reason: "diff does not touch " + rel})
				continue
			}
			newLines, err := patch.ApplyToLines(lines, *fp, patch.MaxFuzz)
			if err != nil {
				results = append(results, fixResult{item: it, status: "failed", reason: err.Error()})
				continue
			}
			lines = newLines
			fileChanged = true
			status := "applied"
			if dryRun {
				status = "dry-run"
			}
			results = append(results, fixResult{item: it, status: status})
		}
		if fileChanged && !dryRun {
			if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
				for i := range results {
					if results[i].status == "applied" && results[i].item.finding.Path == rel {
						results[i].status = "failed"
						results[i].reason = "mkdir: " + err.Error()
					}
				}
				continue
			}
			if err := os.WriteFile(abs, patch.JoinLines(lines, trailingNL), 0o644); err != nil {
				for i := range results {
					if results[i].status == "applied" && results[i].item.finding.Path == rel {
						results[i].status = "failed"
						results[i].reason = "write: " + err.Error()
					}
				}
			}
		}
	}
	return results
}

// --- verification ---

// verifyFixes re-runs the deterministic scan (no AI) and reports each
// applied finding as resolved / still-present / unverifiable, then
// optionally runs the configured test command.
func verifyFixes(ctx context.Context, cfg *config.Config, repoRoot, base, head, scannerSel string, fullScan, verbose bool, applied []fixItem, noVerify, runTestCmd bool) error {
	if noVerify {
		fmt.Fprintln(os.Stderr, "▸ verification skipped (--no-verify)")
	} else {
		fmt.Fprintln(os.Stderr, "▸ re-scanning to verify fixes…")
		vres, err := collectFindings(ctx, cfg, collectOpts{
			RepoRoot: repoRoot, Base: base, Head: head, ScannerSel: scannerSel,
			FullScan: fullScan, Verbose: verbose, AIReview: false, TriageMode: "off",
		})
		if err != nil || vres == nil || vres.EmptyDiff {
			fmt.Fprintf(os.Stderr, "⚠ verification skipped: rescan failed: %v\n", err)
		} else {
			resolved, remaining, unverifiable := 0, 0, 0
			for _, it := range applied {
				switch checkFindingResolved(it.finding, vres.Visible) {
				case "resolved":
					resolved++
				case "unverifiable":
					unverifiable++
					fmt.Fprintf(os.Stderr, "— %s:%d unverifiable (ai-review finding — no deterministic rescan)\n", it.finding.Path, it.finding.Line)
				default:
					remaining++
					fmt.Fprintf(os.Stderr, "✗ %s:%d still reported after fix\n", it.finding.Path, it.finding.Line)
				}
			}
			fmt.Fprintf(os.Stderr, "▸ verify: %d resolved, %d still reported, %d unverifiable\n", resolved, remaining, unverifiable)
		}
	}

	if cmd := strings.TrimSpace(cfg.Fix.TestCmd); cmd != "" {
		if !runTestCmd {
			fmt.Fprintln(os.Stderr, "▸ fix.test_cmd not run (consent not given)")
			return nil
		}
		fmt.Fprintf(os.Stderr, "▸ running fix.test_cmd: %s\n", cmd)
		// test_cmd comes from repo config — consent was gathered
		// explicitly before any files were written.
		tc := exec.Command("sh", "-c", cmd) // nosemgrep: go.security.exec-sh-c
		tc.Dir = repoRoot
		out, err := tc.CombinedOutput()
		if err != nil {
			fmt.Fprintf(os.Stderr, "⚠ fix.test_cmd failed — applied patches may have broken the build:\n%s\n", tailLines(string(out), 20))
		} else {
			fmt.Fprintln(os.Stderr, "▸ fix.test_cmd passed")
		}
	}
	return nil
}

// checkFindingResolved reports whether f still appears in the rescan.
// AI-review findings are unverifiable — a scanner-only rescan can't
// reproduce them. Matching: same fingerprint, or same path + shared
// rule within ±5 lines (fixes can shift line numbers).
func checkFindingResolved(f model.Finding, after []model.Finding) string {
	for _, s := range f.Scanners {
		if s == "ai-review" {
			return "unverifiable"
		}
	}
	for _, g := range after {
		if f.Fingerprint != "" && g.Fingerprint == f.Fingerprint {
			return "present"
		}
		if g.Path == f.Path && shareRuleID(f, g) {
			d := g.Line - f.Line
			if d < 0 {
				d = -d
			}
			if d <= 5 {
				return "present"
			}
		}
	}
	return "resolved"
}

func shareRuleID(a, b model.Finding) bool {
	for _, ra := range a.RuleIDs {
		for _, rb := range b.RuleIDs {
			if ra == rb {
				return true
			}
		}
	}
	return false
}

// tailLines returns the last n lines of s for error display.
func tailLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}
