// Package runners implements the scanner plugin contract.
// Scanners are ALWAYS invoked as subprocesses (LGPL-safe for opengrep).
package runners

import "context"

// Runner is one deterministic scanner that emits SARIF.
type Runner interface {
	Name() string
	// Detect reports whether this runner applies to the repo
	// (e.g. zizmor only when .github/workflows exists).
	Detect(repoRoot string) (ok bool, reason string)
	// Run executes the scanner and returns the path to a SARIF file.
	Run(ctx context.Context, opts RunOpts) (sarifPath string, err error)
	Version() string
}

// RunOpts carries per-scan inputs.
type RunOpts struct {
	RepoRoot     string
	ChangedFiles []string // diff-scope hint (opengrep targets); nil = full repo
	ExtraArgs    []string
	TimeoutSec   int
}
