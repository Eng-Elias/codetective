// Package runners implements the scanner plugin contract.
// Scanners are ALWAYS invoked as subprocesses (LGPL-safe for opengrep).
package runners

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"golang.org/x/sync/errgroup"
)

// Runner is one deterministic scanner that emits SARIF.
type Runner interface {
	Name() string
	// Detect reports whether this runner applies to the repo
	// (e.g. zizmor only when .github/workflows exists).
	Detect(repoRoot string) (ok bool, reason string)
	// Run executes the scanner and returns the path to a SARIF file.
	// A missing binary is not an error — return ErrUnavailable instead.
	Run(ctx context.Context, opts RunOpts) (sarifPath string, err error)
	// Version reports the resolved binary version, "" if unavailable.
	Version() string
}

// ErrUnavailable marks a runner whose binary could not be resolved.
var ErrUnavailable = fmt.Errorf("scanner binary unavailable")

// RunOpts carries per-scan inputs.
type RunOpts struct {
	RepoRoot     string
	RulesDirs    []string // opengrep rules dirs (our own ruleset + repo-local, never registry)
	ChangedFiles []string // diff-scope hint (opengrep targets); nil = full repo
	ExtraArgs    []string
	ScannerArgs  map[string]string // per-scanner extra args from config
	OutDir       string            // scratch dir for SARIF output files
	TimeoutSec   int
}

// registry holds all known runners, keyed by name.
var registry = map[string]func() Runner{}

func register(r Runner) {
	registry[r.Name()] = func() Runner { return r }
}

// All returns every registered runner sorted by name.
func All() []Runner {
	names := make([]string, 0, len(registry))
	for n := range registry {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]Runner, 0, len(names))
	for _, n := range names {
		out = append(out, registry[n]())
	}
	return out
}

// Select resolves a comma-separated --scanners value against the registry.
// Empty value = all runners. Unknown names are an error.
func Select(csv string, disabled map[string]bool) ([]Runner, error) {
	all := All()
	if strings.TrimSpace(csv) == "" {
		enabled := make([]Runner, 0, len(all))
		for _, r := range all {
			if !disabled[r.Name()] {
				enabled = append(enabled, r)
			}
		}
		return enabled, nil
	}
	byName := map[string]Runner{}
	for _, r := range all {
		byName[r.Name()] = r
	}
	var out []Runner
	for _, n := range strings.Split(csv, ",") {
		n = strings.TrimSpace(n)
		r, ok := byName[n]
		if !ok {
			return nil, fmt.Errorf("unknown scanner %q (known: %s)", n, knownNames())
		}
		out = append(out, r)
	}
	return out, nil
}

func knownNames() string {
	var names []string
	for _, r := range All() {
		names = append(names, r.Name())
	}
	return strings.Join(names, ", ")
}

type scannerInstaller interface {
	install(ctx context.Context) error
}

func Install(ctx context.Context, selected []Runner) error {
	var group errgroup.Group
	for _, runner := range selected {
		runner := runner
		group.Go(func() error {
			installer, ok := runner.(scannerInstaller)
			if !ok {
				return fmt.Errorf("%s: scanner does not support pinned installation", runner.Name())
			}
			if err := installer.install(ctx); err != nil {
				return fmt.Errorf("%s install: %w", runner.Name(), err)
			}
			return nil
		})
	}
	return group.Wait()
}
