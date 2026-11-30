// Package diff maps a base..head git diff to changed line sets used for
// finding scoping (keep findings on added-side lines only).
package diff

import (
	"bytes"
	"fmt"
	"os/exec"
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
		return nil, fmt.Errorf("git diff %s...%s: %v: %s", base, head, err, strings.TrimSpace(stderr.String()))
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
		case strings.HasPrefix(line, "+++ b/"):
			cur = strings.TrimPrefix(line, "+++ b/")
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
