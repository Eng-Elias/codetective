// Package baseline persists finding fingerprints and triage verdicts
// across runs so reports can show new/existing/fixed deltas and dropped
// findings stay dropped. The on-disk format is codetective-baseline.json.
package baseline

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Eng-Elias/codetective/internal/model"
)

// FileName is the conventional baseline path inside a repo.
const FileName = "codetective-baseline.json"

// Version is the store schema version. Bump on incompatible changes.
const Version = 1

// Entry is one fingerprinted finding's persisted state.
type Entry struct {
	Fingerprint string         `json:"fingerprint"`
	RuleIDs     []string       `json:"rule_ids,omitempty"`
	Severity    model.Severity `json:"severity"`
	Path        string         `json:"path"`
	Line        int            `json:"line,omitempty"`
	Message     string         `json:"message,omitempty"`
	// Verdict is the remembered triage decision. Restored onto findings
	// the current run did not re-triage, so a dropped finding stays
	// dropped across runs.
	Verdict *model.Verdict `json:"verdict,omitempty"`
	// Ignored marks entries created by '@codetective ignore <fp>' —
	// matching findings are filtered out of every run until removed.
	Ignored   bool   `json:"ignored,omitempty"`
	FirstSeen string `json:"first_seen"` // commit SHA, "" if unknown
	LastSeen  string `json:"last_seen"`
}

// Store is the codetective-baseline.json document.
type Store struct {
	Version   int     `json:"version"`
	UpdatedAt string  `json:"updated_at"`           // RFC3339
	CommitSHA string  `json:"commit_sha,omitempty"` // head that produced it
	Findings  []Entry `json:"findings"`
	// Triage provenance: verdicts are model/prompt dependent, so the
	// store records what produced them and Load-side checks warn on drift.
	TriageModel string `json:"triage_model,omitempty"`
	PromptHash  string `json:"prompt_hash,omitempty"`
}

// Delta classifies current findings against a baseline.
type Delta struct {
	New      []model.Finding // fingerprint absent from baseline
	Existing []model.Finding // fingerprint present in baseline
	Fixed    []Entry         // baseline entries no longer seen
	newSet   map[string]bool
}

// IsNew reports whether fp was absent from the baseline.
func (d *Delta) IsNew(fp string) bool { return d.newSet[fp] }

// Load reads a baseline file. A missing file yields an empty store —
// the first run has nothing to compare against. Corrupt JSON is an
// error: silently resetting would lose tracked state.
func Load(path string) (*Store, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Store{Version: Version, Findings: []Entry{}}, nil
		}
		return nil, fmt.Errorf("baseline read %s: %w", path, err)
	}
	return parseStore(data, path)
}

// LoadGit reads the baseline at repo-relative relPath from a git ref
// (e.g. "origin/main") via `git show`. This is the committed-baseline
// pattern: the baseline file lives in the repo and PRs diff against
// the base branch's version.
func LoadGit(repoRoot, ref, relPath string) (*Store, error) {
	if filepath.IsAbs(relPath) || relPath == "" || strings.HasPrefix(relPath, "..") {
		return nil, fmt.Errorf("baseline path must be repo-relative for --baseline-ref: %q", relPath)
	}
	if strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, " \t\n") {
		return nil, fmt.Errorf("invalid baseline ref %q", ref)
	}
	relPath = filepath.ToSlash(relPath)
	out, err := exec.Command("git", "-C", repoRoot, "show", ref+":"+relPath).Output()
	if err != nil {
		return nil, fmt.Errorf("baseline git show %s:%s: %w", ref, relPath, err)
	}
	return parseStore(out, ref+":"+relPath)
}

func parseStore(data []byte, source string) (*Store, error) {
	var s Store
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("baseline parse %s: %w", source, err)
	}
	if s.Version != Version {
		return nil, fmt.Errorf("baseline %s: unsupported version %d (want %d)", source, s.Version, Version)
	}
	if s.Findings == nil {
		s.Findings = []Entry{}
	}
	return &s, nil
}

// Save writes the store atomically (temp file + rename) so a crashed
// CI run never leaves a half-written baseline.
func Save(path string, s *Store) error {
	s.Version = Version
	s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("baseline mkdir: %w", err)
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("baseline write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("baseline rename %s: %w", path, err)
	}
	return nil
}

// FromFindings builds the store to persist after a run. FirstSeen is
// carried over from prev when the fingerprint already existed; entries
// absent from findings (fixed) are dropped so a regression reappears
// as "new" rather than "existing".
func FromFindings(findings []model.Finding, commitSHA string, prev *Store) *Store {
	s := &Store{
		Version:   Version,
		CommitSHA: commitSHA,
		Findings:  make([]Entry, 0, len(findings)),
	}
	seen := make(map[string]Entry, len(prev.Findings))
	ignored := make(map[string]bool, len(prev.Findings))
	for _, e := range prev.Findings {
		seen[e.Fingerprint] = e
		ignored[e.Fingerprint] = e.Ignored
	}
	// triage provenance: first non-empty model/prompt hash wins
	for _, f := range findings {
		if f.Verdict == nil {
			continue
		}
		if s.TriageModel == "" && f.Verdict.Model != "" {
			s.TriageModel = f.Verdict.Model
		}
		if s.PromptHash == "" && f.Verdict.PromptHash != "" {
			s.PromptHash = f.Verdict.PromptHash
		}
	}
	written := make(map[string]bool, len(findings))
	for _, f := range findings {
		e := Entry{
			Fingerprint: f.Fingerprint,
			RuleIDs:     f.RuleIDs,
			Severity:    f.Severity,
			Path:        f.Path,
			Line:        f.Line,
			Message:     f.Message,
			Verdict:     f.Verdict,
			Ignored:     f.Fingerprint != "" && ignored[f.Fingerprint],
			FirstSeen:   commitSHA,
			LastSeen:    commitSHA,
		}
		if old, ok := seen[f.Fingerprint]; ok {
			e.FirstSeen = old.FirstSeen
			e.Verdict = firstVerdict(e.Verdict, old.Verdict)
			e.Ignored = old.Ignored || e.Ignored
		}
		s.Findings = append(s.Findings, e)
		written[f.Fingerprint] = true
	}
	// carry over ignore markers for findings not seen this run so
	// '@codetective ignore' survives scans where the finding is absent
	for _, old := range prev.Findings {
		if !old.Ignored || written[old.Fingerprint] {
			continue
		}
		s.Findings = append(s.Findings, old)
	}
	sort.Slice(s.Findings, func(i, j int) bool {
		return s.Findings[i].Fingerprint < s.Findings[j].Fingerprint
	})
	return s
}

// firstVerdict prefers the fresh verdict; falls back to the remembered
// one when this run did not re-triage the finding.
func firstVerdict(cur, old *model.Verdict) *model.Verdict {
	if cur != nil {
		return cur
	}
	return old
}

// Compare classifies findings against the store. Callers pass the FULL
// merged set (including triage-dropped) so hidden findings never look
// "fixed".
func (s *Store) Compare(findings []model.Finding) *Delta {
	d := &Delta{New: []model.Finding{}, Existing: []model.Finding{}, Fixed: []Entry{}, newSet: map[string]bool{}}
	inBaseline := make(map[string]bool, len(s.Findings))
	for _, e := range s.Findings {
		inBaseline[e.Fingerprint] = true
	}
	seen := make(map[string]bool, len(findings))
	for _, f := range findings {
		seen[f.Fingerprint] = true
		if inBaseline[f.Fingerprint] {
			d.Existing = append(d.Existing, f)
		} else {
			d.New = append(d.New, f)
			d.newSet[f.Fingerprint] = true
		}
	}
	for _, e := range s.Findings {
		// Ignored entries are suppressed, not resolved — they must not
		// surface as "fixed" every run.
		if e.Ignored {
			continue
		}
		if !seen[e.Fingerprint] {
			d.Fixed = append(d.Fixed, e)
		}
	}
	return d
}

// RestoreVerdicts copies remembered verdicts onto findings this run
// did not re-triage (Verdict == nil). Fresh verdicts always win.
// Returns the number of verdicts restored.
func RestoreVerdicts(findings []model.Finding, s *Store) int {
	byFP := make(map[string]*model.Verdict, len(s.Findings))
	for _, e := range s.Findings {
		if e.Verdict != nil {
			byFP[e.Fingerprint] = e.Verdict
		}
	}
	restored := 0
	for i := range findings {
		if findings[i].Verdict != nil {
			continue
		}
		v, ok := byFP[findings[i].Fingerprint]
		if !ok {
			continue
		}
		cp := *v
		findings[i].Verdict = &cp
		restored++
	}
	return restored
}

// TriageDrift reports whether the store's recorded triage provenance
// disagrees with the current run's verdicts — verdicts are only as
// stable as the model+prompt that produced them.
func (s *Store) TriageDrift(findings []model.Finding) (storedModel, storedHash, curModel, curHash string) {
	storedModel, storedHash = s.TriageModel, s.PromptHash
	for _, f := range findings {
		if f.Verdict == nil {
			continue
		}
		if curModel == "" && f.Verdict.Model != "" {
			curModel = f.Verdict.Model
		}
		if curHash == "" && f.Verdict.PromptHash != "" {
			curHash = f.Verdict.PromptHash
		}
	}
	return storedModel, storedHash, curModel, curHash
}

// IgnoredFPs returns the set of fingerprints marked ignored.
func IgnoredFPs(s *Store) map[string]bool {
	out := map[string]bool{}
	for _, e := range s.Findings {
		if e.Ignored {
			out[e.Fingerprint] = true
		}
	}
	return out
}

// WithoutIgnored drops findings whose fingerprint is marked ignored.
func WithoutIgnored(findings []model.Finding, s *Store) []model.Finding {
	return WithoutFPs(findings, IgnoredFPs(s))
}

// WithoutFPs drops findings whose fingerprint is in fps.
func WithoutFPs(findings []model.Finding, fps map[string]bool) []model.Finding {
	if len(fps) == 0 {
		return findings
	}
	out := make([]model.Finding, 0, len(findings))
	for _, f := range findings {
		if !fps[f.Fingerprint] {
			out = append(out, f)
		}
	}
	return out
}

// Ignore upserts an ignore marker for fp into the store at path and
// saves it. Existing entry metadata is preserved; a bare fp gets a
// minimal entry.
func Ignore(path, fp, commitSHA string) error {
	s, err := Load(path)
	if err != nil {
		return err
	}
	for i := range s.Findings {
		if s.Findings[i].Fingerprint == fp {
			s.Findings[i].Ignored = true
			s.Findings[i].LastSeen = commitSHA
			return Save(path, s)
		}
	}
	s.Findings = append(s.Findings, Entry{
		Fingerprint: fp,
		Ignored:     true,
		FirstSeen:   commitSHA,
		LastSeen:    commitSHA,
	})
	return Save(path, s)
}
