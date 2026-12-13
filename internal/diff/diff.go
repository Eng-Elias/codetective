// Package diff maps a base..head git diff to changed line sets used for
// finding scoping (keep findings on added-side lines only).
package diff

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Map associates repo-relative file paths with the line ranges added
// in the diff (inclusive, 1-based, added/head side only).
type Map map[string][]LineRange

type LineRange struct {
	Start, End int
}

// Contains reports whether line is inside any range of file, expanded
// by contextLines on both sides (the line-drift escape hatch).
func (m Map) Contains(file string, line, contextLines int) bool {
	ranges, ok := m[file]
	if !ok {
		return false
	}
	for _, r := range ranges {
		if line >= r.Start-contextLines && line <= r.End+contextLines {
			return true
		}
	}
	// line 0 = file-level finding (no line info): in scope if file touched
	if line == 0 && len(ranges) > 0 {
		return true
	}
	return false
}

// Files returns the list of changed file paths (scanner target hint).
func (m Map) Files() []string {
	out := make([]string, 0, len(m))
	for f := range m {
		out = append(out, f)
	}
	return out
}

var hunkRe = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// isShallow reports whether the repo is a shallow clone.
func isShallow(repo string) bool {
	// .git may be a file (worktrees/submodules) — cheap heuristic first
	if _, err := os.Stat(filepath.Join(repo, ".git", "shallow")); err == nil {
		return true
	}
	out, err := exec.Command("git", "-C", repo, "rev-parse", "--is-shallow-repository").Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

// plusplusPath extracts the head-side path from a "+++" diff line,
// handling git's C-style quoting of unusual paths (spaces, non-ASCII).
func plusplusPath(line string) string {
	rest := strings.TrimPrefix(line, "+++ ")
	if strings.HasPrefix(rest, `"`) {
		rest = unquoteDiffPath(rest)
	}
	return strings.TrimPrefix(rest, "b/")
}

// unquoteDiffPath strips git's C-style quoting of unusual paths
// (spaces, quotes, non-ASCII). Unquoted paths pass through unchanged.
func unquoteDiffPath(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if uq, err := strconv.Unquote(s); err == nil {
			return uq
		}
	}
	return s
}

// Text returns `git diff -U<n> base...head` output — the review-agent
// input, which needs actual code context rather than bare line ranges.
func Text(repo, base, head string, contextLines int) (string, error) {
	if base == "" {
		return "", fmt.Errorf("diff: base ref required")
	}
	if head == "" {
		head = "HEAD"
	}
	if contextLines < 0 {
		contextLines = 0
	}
	cmd := exec.Command("git", "-C", repo, "diff", "-U"+strconv.Itoa(contextLines), base+"..."+head)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		errmsg := strings.TrimSpace(stderr.String())
		if isShallow(repo) {
			return "", fmt.Errorf("git diff %s...%s failed on a shallow clone: %v: %s\n"+
				"hint: three-dot diffs need the merge-base — in CI check out full history "+
				"(actions/checkout fetch-depth: 0) or run 'git fetch --unshallow'", base, head, err, errmsg)
		}
		return "", fmt.Errorf("git diff %s...%s: %v: %s", base, head, err, errmsg)
	}
	return stdout.String(), nil
}

// ChangedLines runs `git diff --unified=0 base...head` in repo and
// parses the added-side ranges per file. Renames: both old and new
// paths map to the new file's ranges (a finding attributed to either
// path is in scope).
func ChangedLines(repo, base, head string) (Map, error) {
	if base == "" {
		return nil, fmt.Errorf("diff: base ref required")
	}
	if head == "" {
		head = "HEAD"
	}
	cmd := exec.Command("git", "-C", repo, "diff", "--unified=0", base+"..."+head)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		errmsg := strings.TrimSpace(stderr.String())
		if isShallow(repo) {
			return nil, fmt.Errorf("git diff %s...%s failed on a shallow clone: %v: %s\n"+
				"hint: three-dot diffs need the merge-base — in CI check out full history "+
				"(actions/checkout fetch-depth: 0) or run 'git fetch --unshallow'", base, head, err, errmsg)
		}
		return nil, fmt.Errorf("git diff %s...%s: %v: %s", base, head, err, errmsg)
	}
	return Parse(stdout.String()), nil
}

// Parse parses unified-0 diff text into a Map. Exported for testing.
func Parse(diffText string) Map {
	m := Map{}
	var renames [][2]string // (old, new) pairs — resolved after parsing
	var cur string
	var renamedFrom string
	for _, line := range strings.Split(diffText, "\n") {
		switch {
		case strings.HasPrefix(line, "rename from "):
			renamedFrom = strings.TrimPrefix(line, "rename from ")
		case strings.HasPrefix(line, "+++ b/") || strings.HasPrefix(line, `+++ "b/`):
			cur = plusplusPath(line)
			if _, ok := m[cur]; !ok {
				m[cur] = []LineRange{}
			}
			if renamedFrom != "" {
				renames = append(renames, [2]string{renamedFrom, cur})
				renamedFrom = ""
			}
		case strings.HasPrefix(line, "+++ /dev/null"):
			cur = ""
			renamedFrom = ""
		case strings.HasPrefix(line, "@@") && cur != "":
			if match := hunkRe.FindStringSubmatch(line); match != nil {
				start, _ := strconv.Atoi(match[1])
				count := 1
				if match[2] != "" {
					count, _ = strconv.Atoi(match[2])
				}
				if count > 0 {
					m[cur] = append(m[cur], LineRange{Start: start, End: start + count - 1})
				}
			}
		}
	}
	// drop empty entries (pure deletions / mode changes), then alias
	// renamed old paths to the final ranges of their new path — a finding
	// attributed to either path is in scope
	for f, ranges := range m {
		if len(ranges) == 0 {
			delete(m, f)
		}
	}
	for _, pair := range renames {
		if ranges, ok := m[pair[1]]; ok && len(ranges) > 0 {
			m[pair[0]] = ranges
		}
	}
	return m
}
