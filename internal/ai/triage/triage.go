// Package triage is the AI report reviewer: every finding — scanner or
// AI-review — gets a keep/drop/unsure verdict with rationale, optional
// severity re-score, and a composed user-facing comment. Dropped findings
// leave the report but stay in JSON + --show-dropped: the AI layer is a
// recommendation layer, never a silent delete.
package triage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"

	"golang.org/x/sync/errgroup"

	"github.com/Eng-Elias/codetective/internal/ai"
	"github.com/Eng-Elias/codetective/internal/model"
)

// Options configures one triage pass over the merged finding set.
type Options struct {
	Client   *ai.Client
	RepoRoot string
	// Findings is the merged, deduped, diff-filtered set. Verdicts are
	// applied onto a copy — the input slice is not mutated.
	Findings []model.Finding

	BatchSize    int   // max findings per LLM call; default 20
	ContextLines int   // code context ±N lines around each finding; default 8
	Concurrency  int   // parallel batch calls; default 2
	Narrative    *bool // generate "what matters" summary; default true
	Logf         func(format string, args ...any)
}

func (o *Options) withDefaults() {
	if o.BatchSize <= 0 {
		o.BatchSize = 20
	}
	if o.ContextLines <= 0 {
		o.ContextLines = 8
	}
	if o.Concurrency <= 0 {
		o.Concurrency = 2
	}
	if o.Narrative == nil {
		t := true
		o.Narrative = &t
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
}

// Result reports the triage pass.
type Result struct {
	// Findings is the input set with Verdicts applied (same order).
	Findings []model.Finding
	// Narrative is the "what matters" summary for the sticky comment;
	// empty when disabled or generation failed.
	Narrative string

	Batches         int // LLM batch calls planned
	Completed       int // batches that returned parseable verdicts
	Failed          int // batches that errored (provider, parse, turns)
	Skipped         int // batches never started (budget exhausted)
	Unreviewed      int // findings left without a verdict
	BudgetExhausted bool
	Model           string // model that served verdicts (first response)
	Warnings        []string
}

// batchOutcome is one LLM-call slot.
type batchOutcome struct {
	verdicts   map[int]rawVerdict // batch-local index → verdict
	model      string
	promptHash string
	err        error
	skipped    bool
}

// Triage reviews every finding and applies verdicts. Order is stable:
// findings are sorted (path, line) for batching but results map back to
// input positions, so output order matches input.
func Triage(ctx context.Context, opts Options) (*Result, error) {
	opts.withDefaults()
	res := &Result{Findings: append([]model.Finding(nil), opts.Findings...)}
	if len(res.Findings) == 0 {
		return res, nil
	}

	// Indices sorted by (path, line) for deterministic batching.
	order := make([]int, len(res.Findings))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		fa, fb := res.Findings[order[a]], res.Findings[order[b]]
		if fa.Path != fb.Path {
			return fa.Path < fb.Path
		}
		return fa.Line < fb.Line
	})

	batches := packBatches(res.Findings, order, opts.BatchSize)
	res.Batches = len(batches)
	opts.Logf("triage: %d findings → %d batch(es)", len(res.Findings), len(batches))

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
			sys, user, ph := buildBatchPrompt(res.Findings, batch, opts.RepoRoot, opts.ContextLines)
			outcomes[bi].promptHash = ph
			resp, err := opts.Client.Complete(gctx, ai.Request{
				Agent:    "triage",
				Messages: []ai.Message{{Role: ai.RoleSystem, Content: sys}, {Role: ai.RoleUser, Content: user}},
				// temperature 0: verdicts should be as reproducible as the
				// provider allows (still not guaranteed — hence audit fields)
				Temperature: float64Ptr(0),
			})
			if err != nil {
				outcomes[bi].err = err
				if errors.Is(err, ai.ErrBudgetExceeded) {
					exhausted.Store(true)
				}
				opts.Logf("triage batch %d: %v", bi, err)
				return nil
			}
			vs, warns, err := parseVerdicts(resp.Content)
			if err != nil {
				outcomes[bi].err = fmt.Errorf("parse verdicts: %w (content: %s)", err, truncate(resp.Content, 200))
				opts.Logf("triage batch %d: %v", bi, outcomes[bi].err)
				return nil
			}
			outcomes[bi].verdicts = vs
			outcomes[bi].model = resp.Model
			addWarn(warns...)
			return nil
		})
	}
	_ = g.Wait()

	// Apply verdicts in batch order — deterministic.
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
			if res.Model == "" {
				res.Model = o.model
			}
			for localIdx, globalIdx := range batch {
				v, ok := o.verdicts[localIdx]
				if !ok {
					continue
				}
				if w := applyVerdict(&res.Findings[globalIdx], v, o.model, o.promptHash); w != "" {
					addWarn(w)
				}
			}
		}
	}
	res.Unreviewed = countUnreviewed(res.Findings)

	// Narrative: one extra call over the kept set.
	if *opts.Narrative && !res.BudgetExhausted {
		res.Narrative = generateNarrative(ctx, opts, res.Findings)
	}

	opts.Logf("triage: %d/%d batches ok, %d unreviewed, %d kept-visible findings",
		res.Completed, res.Batches, res.Unreviewed, countVisible(res.Findings))
	return res, nil
}

// packBatches groups finding indices by path (files sorted) and packs
// them into batches of ≤size, keeping each file's findings together
// where possible. A single file larger than size is split.
func packBatches(findings []model.Finding, order []int, size int) [][]int {
	// group indices by path
	byPath := map[string][]int{}
	var paths []string
	for _, i := range order {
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
				// file alone exceeds batch — take a full chunk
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

func countUnreviewed(fs []model.Finding) int {
	n := 0
	for _, f := range fs {
		if f.Verdict == nil {
			n++
		}
	}
	return n
}

func countVisible(fs []model.Finding) int {
	n := 0
	for _, f := range fs {
		if f.Visible() {
			n++
		}
	}
	return n
}

func float64Ptr(v float64) *float64 { return &v }

func sha256Short(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])[:16]
}
