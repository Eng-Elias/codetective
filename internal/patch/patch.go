// Package patch parses and applies unified diffs — the currency of
// AI-suggested fixes (v0.4 round 4). The parser is lenient about
// prose/fences around the diff and missing git headers; the applier
// is strict about WHERE changes land: it content-matches every hunk
// and refuses ambiguous or stale patches rather than guessing.
package patch

import (
	"fmt"
	"path"
	"strconv"
	"strings"
)

// Hunk is one @@ section of a unified diff.
type Hunk struct {
	OldStart int      // 1-based line in the old file where the hunk begins
	OldCount int      // lines consumed from the old file
	NewStart int      // 1-based line in the new file
	NewCount int      // lines produced in the new file
	Lines    []string // raw hunk lines: ' ' context, '-' removed, '+' added
}

// OldImage returns the lines the hunk expects to find in the old file
// (context + removals, prefixes stripped).
func (h Hunk) OldImage() []string {
	var out []string
	for _, l := range h.Lines {
		if l == "" {
			continue // "\ No newline" marker rows never appear in Lines
		}
		switch l[0] {
		case ' ', '-':
			out = append(out, l[1:])
		}
	}
	return out
}

// NewImage returns the lines the hunk produces (context + additions).
func (h Hunk) NewImage() []string {
	var out []string
	for _, l := range h.Lines {
		if l == "" {
			continue
		}
		switch l[0] {
		case ' ', '+':
			out = append(out, l[1:])
		}
	}
	return out
}

// FilePatch is one file's worth of hunks from a unified diff.
type FilePatch struct {
	OldPath string // repo-relative, "" when /dev/null (new file)
	NewPath string // repo-relative, "" when /dev/null (deletion)
	Hunks   []Hunk
}

// IsNew reports whether the patch creates OldPath's file.
func (fp FilePatch) IsNew() bool { return fp.OldPath == "" }

// IsDelete reports whether the patch deletes NewPath's file.
func (fp FilePatch) IsDelete() bool { return fp.NewPath == "" }

// Path returns the repo-relative path this patch writes to.
func (fp FilePatch) Path() string {
	if fp.NewPath != "" {
		return fp.NewPath
	}
	return fp.OldPath
}

// MaxFuzz is the default line-drift window the applier searches when a
// hunk doesn't land exactly at its stated old-start.
const MaxFuzz = 30

// ParseUnified extracts file patches from text that may contain prose,
// markdown fences, or multiple concatenated diffs. It tolerates missing
// "diff --git"/"index" headers — a bare "--- a/x\n+++ b/x\n@@ ..." block
// is enough.
//
// Hunk bodies are consumed by DECLARED line counts, not prefix guessing:
// a removed line "-- foo" renders as "--- foo" and an added "++ bar" as
// "+++ bar", which would otherwise be mistaken for file headers.
func ParseUnified(s string) ([]FilePatch, error) {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	var out []FilePatch
	var cur *FilePatch
	var hunk *Hunk
	var oldSeen, newSeen int

	flushHunk := func() {
		if hunk != nil && cur != nil {
			cur.Hunks = append(cur.Hunks, *hunk)
		}
		hunk, oldSeen, newSeen = nil, 0, 0
	}
	flushFile := func() {
		flushHunk()
		if cur != nil && len(cur.Hunks) > 0 {
			out = append(out, *cur)
		}
		cur = nil
	}

	for i := 0; i < len(lines); i++ {
		l := lines[i]
		if l == "" {
			// Truly empty line: inside a hunk it is a malformed-but-common
			// empty context line; outside, skip.
			if hunk != nil {
				hunk.Lines = append(hunk.Lines, " ")
				oldSeen++
				newSeen++
				if oldSeen >= hunk.OldCount && newSeen >= hunk.NewCount {
					flushHunk()
				}
			}
			continue
		}
		c := l[0]
		if hunk != nil {
			switch c {
			case '\\':
				continue // "\ No newline at end of file"
			case ' ', '-', '+':
				hunk.Lines = append(hunk.Lines, l)
				if c != '+' {
					oldSeen++
				}
				if c != '-' {
					newSeen++
				}
				if oldSeen >= hunk.OldCount && newSeen >= hunk.NewCount {
					flushHunk()
				}
				continue
			default:
				// Line doesn't belong to the hunk — close it and fall
				// through to outer parsing.
				flushHunk()
			}
		}
		switch {
		case strings.HasPrefix(l, "diff --git "):
			flushFile()
			cur = &FilePatch{}
		case strings.HasPrefix(l, "--- "):
			if cur == nil {
				cur = &FilePatch{}
			}
			cur.OldPath = cleanDiffPath(strings.TrimSpace(l[4:]))
		case strings.HasPrefix(l, "+++ "):
			if cur == nil {
				cur = &FilePatch{}
			}
			cur.NewPath = cleanDiffPath(strings.TrimSpace(l[4:]))
		case strings.HasPrefix(l, "@@"):
			if h := parseHunkHeader(l); h != nil {
				if cur == nil {
					cur = &FilePatch{}
				}
				hunk = h
				oldSeen, newSeen = 0, 0
			}
		}
	}
	flushFile()
	if len(out) == 0 {
		return nil, fmt.Errorf("no unified diff found")
	}
	for _, fp := range out {
		if fp.Path() == "" {
			return nil, fmt.Errorf("diff hunk without file path")
		}
	}
	return out, nil
}

// parseHunkHeader parses "@@ -a[,b] +c[,d] @@ optional section".
func parseHunkHeader(l string) *Hunk {
	i := strings.Index(l, "@@")
	if i < 0 {
		return nil
	}
	rest := l[i+2:]
	j := strings.Index(rest, "@@")
	if j < 0 {
		return nil
	}
	ranges := strings.Fields(rest[:j])
	if len(ranges) < 2 {
		return nil
	}
	oldStart, oldCount, ok1 := parseRange(ranges[0], '-')
	newStart, newCount, ok2 := parseRange(ranges[1], '+')
	if !ok1 || !ok2 {
		return nil
	}
	return &Hunk{OldStart: oldStart, OldCount: oldCount, NewStart: newStart, NewCount: newCount}
}

func parseRange(s string, prefix byte) (start, count int, ok bool) {
	if s == "" || s[0] != prefix {
		return 0, 0, false
	}
	body := s[1:]
	if k := strings.IndexByte(body, ','); k >= 0 {
		start, _ = strconv.Atoi(body[:k])
		count, _ = strconv.Atoi(body[k+1:])
	} else {
		start, _ = strconv.Atoi(body)
		count = 1
	}
	return start, count, true
}

// cleanDiffPath normalizes "a/x", "b/x", "/dev/null", timestamps.
// Timestamps appear in `diff -u` output as "path\tdate" or "path date";
// a space only splits when the tail looks like a date (leading digit)
// so paths containing spaces survive.
func cleanDiffPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "/dev/null" {
		return ""
	}
	if i := strings.IndexByte(p, '\t'); i >= 0 {
		p = p[:i]
	} else if i := strings.IndexByte(p, ' '); i >= 0 {
		if j := i + 1; j < len(p) && p[j] >= '0' && p[j] <= '9' {
			p = p[:i]
		}
	}
	p = strings.ReplaceAll(p, "\\", "/")
	for _, pre := range []string{"a/", "b/"} {
		if strings.HasPrefix(p, pre) {
			p = p[len(pre):]
			break
		}
	}
	return path.Clean(p)
}

// ApplyError describes why a patch could not be applied. Callers must
// surface it — never retry-guess a different location.
type ApplyError struct {
	Path    string
	Reason  string
	Details string
}

func (e *ApplyError) Error() string {
	if e.Details != "" {
		return fmt.Sprintf("patch %s: %s (%s)", e.Path, e.Reason, e.Details)
	}
	return fmt.Sprintf("patch %s: %s", e.Path, e.Reason)
}

// ApplyToLines applies one FilePatch to file content lines. Fuzz is the
// max line drift tolerated per hunk (use MaxFuzz or 0 for exact-only).
// Returns the new lines, or an *ApplyError — ambiguous matches and
// stale context are hard failures, never silent misapplication.
func ApplyToLines(lines []string, fp FilePatch, fuzz int) ([]string, error) {
	if fp.IsDelete() {
		return nil, &ApplyError{Path: fp.Path(), Reason: "file deletion not supported"}
	}
	if len(fp.Hunks) == 0 {
		return nil, &ApplyError{Path: fp.Path(), Reason: "patch has no hunks"}
	}
	// Verify hunk order is sane; apply top-down tracking line delta.
	out := append([]string(nil), lines...)
	delta := 0
	for hi, h := range fp.Hunks {
		oldImg := h.OldImage()
		newImg := h.NewImage()
		// Search center: stated old position adjusted by edits so far.
		center := h.OldStart + delta
		pos, err := locateHunk(out, oldImg, center, fuzz)
		if err != nil {
			return nil, &ApplyError{
				Path:    fp.Path(),
				Reason:  fmt.Sprintf("hunk %d does not apply", hi+1),
				Details: err.Error(),
			}
		}
		// pos is 0-based start of old image in out.
		replacement := append([]string(nil), newImg...)
		out = splice(out, pos, len(oldImg), replacement)
		delta += len(newImg) - len(oldImg)
	}
	return out, nil
}

// locateHunk finds where oldImg occurs in lines, searching outward from
// center (1-based). Returns 0-based position. Fails loudly on zero or
// multiple matches — the patch must not guess.
func locateHunk(lines, oldImg []string, center, fuzz int) (int, error) {
	if len(oldImg) == 0 {
		// Pure insertion with no context: "-N,0" means insert AFTER old
		// line N, i.e. at 0-based index N. Only the stated position is
		// meaningful — bound-check and accept.
		p := center
		if p < 0 {
			p = 0
		}
		if p > len(lines) {
			return 0, fmt.Errorf("insertion point %d beyond end of file (%d lines)", center, len(lines))
		}
		return p, nil
	}
	lo := center - fuzz
	if lo < 1 {
		lo = 1
	}
	hi := center + fuzz
	if hi+len(oldImg)-1 > len(lines) {
		hi = len(lines) - len(oldImg) + 1
	}
	if hi < lo {
		return 0, fmt.Errorf("file too short for hunk (%d lines, need %d)", len(lines), len(oldImg))
	}
	var matches []int
	for p := lo; p <= hi; p++ {
		if imageMatches(lines[p-1:p-1+len(oldImg)], oldImg) {
			matches = append(matches, p-1)
		}
	}
	switch len(matches) {
	case 0:
		return 0, fmt.Errorf("context not found near line %d (searched ±%d)", center, fuzz)
	case 1:
		return matches[0], nil
	default:
		return 0, fmt.Errorf("ambiguous: %d candidate locations near line %d — refusing to guess", len(matches), center)
	}
}

// imageMatches compares content lines ignoring trailing whitespace —
// the most common benign drift between model output and file bytes.
func imageMatches(got, want []string) bool {
	for i := range want {
		if strings.TrimRight(got[i], " \t") != strings.TrimRight(want[i], " \t") {
			return false
		}
	}
	return true
}

func splice(lines []string, pos, delCount int, ins []string) []string {
	out := make([]string, 0, len(lines)-delCount+len(ins))
	out = append(out, lines[:pos]...)
	out = append(out, ins...)
	out = append(out, lines[pos+delCount:]...)
	return out
}

// SplitLines converts file bytes to lines, dropping the single
// trailing-empty element produced by a final newline.
func SplitLines(data []byte) []string {
	s := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// JoinLines renders lines back to file bytes, preserving a trailing
// newline when the original had one (callers pass hadTrailingNL).
func JoinLines(lines []string, trailingNewline bool) []byte {
	s := strings.Join(lines, "\n")
	if trailingNewline && s != "" {
		s += "\n"
	}
	return []byte(s)
}

// HasTrailingNewline reports whether data ends with a newline.
func HasTrailingNewline(data []byte) bool {
	return len(data) > 0 && data[len(data)-1] == '\n'
}

// FileFor returns the repo-relative path a parsed patch writes.
// Useful when matching model output back to findings.
func (fp FilePatch) String() string { return fp.Path() }

// ContainsPath reports whether diff parses as unified diff and includes
// at least one file patch for wantPath. Used to validate model-emitted
// fixes before they are stored on a finding.
func ContainsPath(diff, wantPath string) bool {
	fps, err := ParseUnified(diff)
	if err != nil {
		return false
	}
	for _, fp := range fps {
		if fp.Path() == wantPath {
			return true
		}
	}
	return false
}
