// Package fix generates minimal unified-diff patches for findings that
// don't already carry one (v0.4 round 4). It is a gap-filler: patches
// proposed inline by the review agent or triage verdict are reused
// untouched. Every emitted diff is validated — it must parse as unified
// diff and touch the finding's own file — before it lands on the
// Finding. Application is a separate, user-confirmed step
// ('codetective fix'); this package only recommends.
package fix

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"

	"golang.org/x/sync/errgroup"

	"github.com/Eng-Elias/codetective/internal/ai"
	"github.com/Eng-Elias/codetective/internal/model"
)

// Options configures one fix-suggestion pass.
type Options struct {
	Client   *ai.Client
	RepoRoot string
	// Findings is the kept (visible) set. SuggestedFix is filled onto a
	// copy — input is not mutated.
	Findings []model.Finding

	BatchSize    int // max findings per LLM call; default 5
	ContextLines int // code context ±N lines per finding; default 8
	Concurrency  int // parallel batch calls; default 2
	Logf         func(format string, args ...any)
}

func (o *Options) withDefaults() {
	if o.BatchSize <= 0 {
		o.BatchSize = 5
	}
	if o.ContextLines <= 0 {
		o.ContextLines = 8
	}
	if o.Concurrency <= 0 {
		o.Concurrency = 2
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
}

// Result reports the fix-suggestion pass.
type Result struct {
	// Findings is the input set with SuggestedFix attached where
	// generation succeeded (same order as input).
	Findings []model.Finding

	Batches         int  // LLM calls planned
	Completed       int  // batches that returned parseable output
	Failed          int  // batches that errored
	Skipped         int  // batches never started (budget exhausted)
	Generated       int  // findings that gained a SuggestedFix
	AlreadyHad      int  // findings that already carried one
	Ineligible      int  // dropped/unreviewed findings not considered
	BudgetExhausted bool
	Warnings        []string
}

// batchOutcome is one LLM-call slot.
type batchOutcome struct {
	fixes   map[int]rawFix // batch-local index → fix
	model   string
	err     error
	skipped bool
}

// Suggest fills SuggestedFix on eligible findings. Only visible
// findings are considered — suggesting patches for triage-dropped
// noise would waste tokens and clutter output.
func Suggest(ctx context.Context, opts Options) (*Result, error) {
	opts.withDefaults()
	res := &Result{Findings: append([]model.Finding(nil), opts.Findings...)}

	// Eligible = visible, no existing fix. Track input indices.
	var eligible []int
	for i, f := range res.Findings {
		switch {
		case !f.Visible():
			res.Ineligible++
		case f.SuggestedFix != nil:
			res.AlreadyHad++
		default:
			eligible = append(eligible, i)
		}
	}
	if len(eligible) == 0 {
		return res, nil
	}

	// Sort eligible by (path, line) for deterministic batching.
	sort.SliceStable(eligible, func(a, b int) bool {
		fa, fb := res.Findings[eligible[a]], res.Findings[eligible[b]]
		if fa.Path != fb.Path {
			return fa.Path < fb.Path
		}
		return fa.Line < fb.Line
	})

	batches := packFixBatches(res.Findings, eligible, opts.BatchSize)
	res.Batches = len(batches)
	opts.Logf("fix: %d finding(s) need patches → %d batch(es)", len(eligible), len(batches))

	outcomes := make([]batchOutcome, len(batches))
	var exhausted atomic.Bool
	var warnMu sync.Mutex
	addWarn := func(w ...string) {
		if len(w) == 0 {
			return
		}
		warnMu.Lock()
		res.Warnings = append(res.Warnings, w...)
		warnMu.Unlock()
	}

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(opts.Concurrency)
	for bi, batch := range batches {
		bi, batch := bi, batch
		g.Go(func() error {
			if exhausted.Load() {
				outcomes[bi].skipped = true
				return nil
			}
			sys, user := buildFixPrompt(res.Findings, batch, opts.RepoRoot, opts.ContextLines)
			resp, err := opts.Client.Complete(gctx, ai.Request{
				Agent:       "fix",
				Messages:    []ai.Message{{Role: ai.RoleSystem, Content: sys}, {Role: ai.RoleUser, Content: user}},
				Temperature: float64Ptr(0),
			})
			if err != nil {
				outcomes[bi].err = err
				if errors.Is(err, ai.ErrBudgetExceeded) {
					exhausted.Store(true)
				}
				opts.Logf("fix batch %d: %v", bi, err)
				return nil
			}
			fixes, warns, err := parseFixes(resp.Content)
			if err != nil {
				outcomes[bi].err = fmt.Errorf("parse fixes: %w (content: %s)", err, truncate(resp.Content, 200))
				opts.Logf("fix batch %d: %v", bi, outcomes[bi].err)
				return nil
			}
			outcomes[bi].fixes = fixes
			outcomes[bi].model = resp.Model
			addWarn(warns...)
			return nil
		})
	}
	_ = g.Wait()

	// Apply results in batch order — deterministic.
	for bi, batch := range batches {
		o := outcomes[bi]
		switch {
		case o.skipped:
			res.Skipped++
		case o.err != nil:
			res.Failed++
			if errors.Is(o.err, ai.ErrBudgetExceeded) {
				res.BudgetExhausted = true
			}
		default:
			res.Completed++
			for localIdx, globalIdx := range batch {
				x, ok := o.fixes[localIdx]
				if !ok {
					continue
				}
				f := &res.Findings[globalIdx]
				if validateFix(x.Diff, f.Path) {
					f.SuggestedFix = &model.Fix{Diff: x.Diff, Summary: x.Summary}
					res.Generated++
				} else {
					addWarn(fmt.Sprintf("%s:%d: generated fix rejected (bad diff or wrong file)", f.Path, f.Line))
				}
			}
		}
	}

	opts.Logf("fix: %d generated, %d already had, %d/%d batches ok",
		res.Generated, res.AlreadyHad, res.Completed, res.Batches)
	return res, nil
}

// packFixBatches groups eligible indices by path and packs into batches
// of ≤size, keeping each file's findings together where possible.
func packFixBatches(findings []model.Finding, eligible []int, size int) [][]int {
	byPath := map[string][]int{}
	var paths []string
	for _, i := range eligible {
		p := findings[i].Path
		if _, ok := byPath[p]; !ok {
			paths = append(paths, p)
		}
		byPath[p] = append(byPath[p], i)
	}
	sort.Strings(paths)

	var batches [][]int
	var cur []int
	flush := func() {
		if len(cur) > 0 {
			batches = append(batches, cur)
			cur = nil
		}
	}
	for _, p := range paths {
		group := byPath[p]
		for len(group) > 0 {
			if len(group) > size {
				flush()
				batches = append(batches, group[:size])
				group = group[size:]
				continue
			}
			if len(cur)+len(group) > size {
				flush()
			}
			cur = append(cur, group...)
			group = nil
		}
	}
	flush()
	return batches
}
