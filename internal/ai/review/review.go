package review

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"golang.org/x/sync/errgroup"

	"github.com/Eng-Elias/codetective/internal/ai"
	"github.com/Eng-Elias/codetective/internal/diff"
	"github.com/Eng-Elias/codetective/internal/model"
)

// Options configures one review pass over a diff.
type Options struct {
	Client   *ai.Client
	RepoRoot string
	// DiffText is `git diff -U<n> base...head`; DiffMap is the
	// --unified=0 added-line map used for anchoring. Both come from the
	// same base/head pair.
	DiffText string
	DiffMap  diff.Map
	Skills   []Skill

	ChunkBytes       int // per-chunk prompt budget; default 48KiB
	MaxFullFileLines int // include whole file when ≤ N lines; default 400
	AnchorTolerance  int // lines a finding may drift and still snap; default 3
	Concurrency      int // parallel agent tasks; default 4
	Logf             func(format string, args ...any)
	// SkipGlobs drops diff sections whose head path matches (config
	// path_instructions skip). PathNotes appends per-glob instruction
	// text to matching file blocks in the prompt.
	SkipGlobs []string
	PathNotes []PathNote
}

// PathNote is one glob-scoped instruction appended to matching file
// blocks in the review prompt.
type PathNote struct {
	Glob string
	Text string
}

func (o *Options) withDefaults() {
	if o.ChunkBytes <= 0 {
		o.ChunkBytes = 48 << 10
	}
	if o.MaxFullFileLines <= 0 {
		o.MaxFullFileLines = 400
	}
	if o.AnchorTolerance < 0 {
		o.AnchorTolerance = 3
	}
	if o.Concurrency <= 0 {
		o.Concurrency = 4
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
}

// Result reports what the review pass produced.
type Result struct {
	Findings  []model.Finding // deduped, anchored, ready for the pipeline
	Tasks     int             // skill × chunk tasks planned
	Completed int             // tasks that produced a parseable answer
	Failed    int             // tasks that errored (provider, parse, turns)
	Skipped   int             // tasks never started (budget exhausted)

	Anchor AnchorStats
	// BudgetExhausted is true when the LLM budget stopped the run —
	// Findings holds partial results, per the graceful-degradation rule.
	BudgetExhausted bool
	Warnings        []string
}

// taskOutcome is one skill×chunk result slot — indexed so merge order
// stays deterministic regardless of completion order.
type taskOutcome struct {
	findings []model.Finding
	warnings []string
	err      error
	skipped  bool
}

// Review runs every skill over every diff chunk and merges the results.
// Order is deterministic: chunks follow git's sorted paths, skills are
// sorted by ID, and findings reassemble in task order.
func Review(ctx context.Context, opts Options) (*Result, error) {
	opts.withDefaults()
	res := &Result{}

	var blocks []string
	totalFiles := 0
	for _, s := range splitSections(opts.DiffText) {
		if s.isSkippable() || matchAny(opts.SkipGlobs, s.path) {
			continue
		}
		blk := s.render(opts.RepoRoot, opts.MaxFullFileLines)
		if note := notesFor(opts.PathNotes, s.path); note != "" {
			blk += "\nPath instructions for this file:\n" + note + "\n"
		}
		blocks = append(blocks, blk)
		totalFiles++
	}
	if totalFiles == 0 {
		return res, nil // empty or unreviewable diff
	}
	chunks := packChunks(blocks, opts.ChunkBytes)

	// Skill-major task order: all chunks for skill A, then skill B.
	// Keeps per-skill prompt prefixes stable for provider caching.
	type task struct {
		skill Skill
		chunk int
	}
	var tasks []task
	for _, sk := range opts.Skills {
		for ci := range chunks {
			tasks = append(tasks, task{skill: sk, chunk: ci})
		}
	}
	res.Tasks = len(tasks)
	opts.Logf("ai-review: %d file(s) → %d chunk(s) × %d skill(s) = %d task(s)",
		totalFiles, len(chunks), len(opts.Skills), len(tasks))

	outcomes := make([]taskOutcome, len(tasks))
	tools := NewToolExecutor(opts.RepoRoot)
	var exhausted atomic.Bool
	var warnMu sync.Mutex
	addWarn := func(w []string) {
		if len(w) == 0 {
			return
		}
		warnMu.Lock()
		res.Warnings = append(res.Warnings, w...)
		warnMu.Unlock()
	}

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(opts.Concurrency)
	for i, t := range tasks {
		i, t := i, t
		g.Go(func() error {
			if exhausted.Load() {
				outcomes[i].skipped = true
				return nil
			}
			a := &agent{client: opts.Client, tools: tools, skill: t.skill, logf: opts.Logf}
			prompt := taskPrompt(t.skill, chunks[t.chunk].blocks, totalFiles)
			fs, warns, err := reviewChunk(gctx, a, prompt)
			outcomes[i].findings = fs
			outcomes[i].warnings = warns
			outcomes[i].err = err
			if err != nil {
				if errors.Is(err, ai.ErrBudgetExceeded) {
					exhausted.Store(true)
				}
				opts.Logf("ai-review %s chunk %d: %v", t.skill.ID, t.chunk, err)
			}
			return nil // per-task failures are data, not fatal
		})
	}
	_ = g.Wait()

	// Merge in task order → stable output. BudgetExhausted is derived
	// here (not in goroutines) to stay race-free.
	var all []model.Finding
	for _, o := range outcomes {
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
		}
		addWarn(o.warnings)
		all = append(all, o.findings...)
	}

	anchored, stats := Anchor(all, opts.DiffMap, opts.AnchorTolerance)
	res.Anchor = stats
	res.Findings = model.Dedupe(anchored)
	opts.Logf("ai-review: %d finding(s) raw → %d after anchor/dedupe (snapped %d, file-level %d, dropped %d)",
		len(all), len(res.Findings), stats.Snapped, stats.FileLevel, stats.Dropped)
	return res, nil
}

// String gives a one-line summary for verbose scan output.
func (r *Result) String() string {
	return fmt.Sprintf("ai-review: %d tasks (%d ok, %d failed, %d skipped), %d findings",
		r.Tasks, r.Completed, r.Failed, r.Skipped, len(r.Findings))
}
