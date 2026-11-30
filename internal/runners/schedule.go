package runners

import (
	"context"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/Eng-Elias/codetective/internal/model"
	"github.com/Eng-Elias/codetective/internal/sarif"
)

// Outcome is what one runner produced — findings, a skip reason, or an error.
// Exactly one of the three is meaningful:
//   - Skip != ""      → runner didn't run (n/a for repo or binary missing)
//   - Err != nil      → runner ran and failed (scan continues with others)
//   - otherwise       → Findings/SARIFPath are valid (possibly zero findings)
type Outcome struct {
	Runner    string
	Findings  []model.Finding
	SARIFPath string
	Err       error
	Skip      string
}

// RunAll executes every runner concurrently and collects outcomes.
// Wall clock = slowest runner, not the sum. A failing runner never
// cancels the others — the caller decides what "all failed" means.
func RunAll(ctx context.Context, rs []Runner, opts RunOpts, repoRoot string) []Outcome {
	outcomes := make([]Outcome, len(rs))
	var g errgroup.Group
	for i, r := range rs {
		i, r := i, r
		g.Go(func() error {
			outcomes[i] = runOne(ctx, r, opts, repoRoot)
			return nil // never propagate — per-runner isolation
		})
	}
	_ = g.Wait()
	return outcomes
}

func runOne(ctx context.Context, r Runner, opts RunOpts, repoRoot string) Outcome {
	oc := Outcome{Runner: r.Name()}
	ok, reason := r.Detect(repoRoot)
	if !ok {
		oc.Skip = "n/a: " + reason
		return oc
	}
	// per-runner scratch dir so SARIF files don't collide; apply
	// per-scanner extra args from config
	sub := opts
	sub.OutDir = ""
	if extra, ok := opts.ScannerArgs[r.Name()]; ok && extra != "" {
		sub.ExtraArgs = append(sub.ExtraArgs, strings.Fields(extra)...)
	}
	sarifPath, err := r.Run(ctx, sub)
	if err != nil {
		if err == ErrUnavailable || isWrapped(err, ErrUnavailable) {
			oc.Skip = err.Error()
			return oc
		}
		oc.Err = err
		return oc
	}
	oc.SARIFPath = sarifPath
	fs, err := sarif.ParseFile(sarifPath, r.Name(), repoRoot)
	if err != nil {
		oc.Err = err
		return oc
	}
	oc.Findings = fs
	return oc
}

func isWrapped(err, target error) bool {
	for err != nil {
		if err == target {
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

// Summarize splits outcomes into findings, warnings (skips+errors), and
// reports whether every runner that attempted to scan failed.
func Summarize(outcomes []Outcome) (findings []model.Finding, warnings []string, ranOK, failed int) {
	for _, oc := range outcomes {
		switch {
		case oc.Skip != "":
			warnings = append(warnings, oc.Runner+": "+oc.Skip)
		case oc.Err != nil:
			warnings = append(warnings, oc.Runner+": error: "+oc.Err.Error())
			failed++
		default:
			ranOK++
			findings = append(findings, oc.Findings...)
		}
	}
	return findings, warnings, ranOK, failed
}
