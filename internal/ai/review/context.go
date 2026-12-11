package review

import (
	"fmt"

	"github.com/bmatcuk/doublestar/v4"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// fileSection is one file's slice of the unified diff.
type fileSection struct {
	path    string // head-side path ("" for deletions)
	deleted bool
	text    string // full "diff --git ..." block
}

// splitSections breaks unified diff text into per-file sections on the
// "diff --git " boundary. Order is preserved (git emits sorted paths).
func splitSections(diffText string) []fileSection {
	var out []fileSection
	var cur strings.Builder
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		sec := cur.String()
		cur.Reset()
		out = append(out, fileSection{
			path:    sectionPath(sec),
			deleted: strings.Contains(sec, "\n+++ /dev/null") || strings.HasPrefix(sec, "+++ /dev/null"),
			text:    sec,
		})
	}
	for _, line := range strings.SplitAfter(diffText, "\n") {
		if strings.HasPrefix(line, "diff --git ") && cur.Len() > 0 {
			flush()
		}
		cur.WriteString(line)
	}
	flush()
	return out
}

// sectionPath extracts the head-side path from a diff section via its
// "+++ b/…" line (same rule the diff package uses).
func sectionPath(sec string) string {
	for _, line := range strings.Split(sec, "\n") {
		if strings.HasPrefix(line, "+++ ") {
			rest := strings.TrimPrefix(line, "+++ ")
			if strings.HasPrefix(rest, `"`) {
				if uq, err := strconv.Unquote(rest); err == nil {
					rest = uq
				}
			}
			if rest == "/dev/null" {
				return ""
			}
			return strings.TrimPrefix(rest, "b/")
		}
	}
	// Fallback: "diff --git a/x b/y" — take the b/ side.
	for _, line := range strings.Split(sec, "\n") {
		if strings.HasPrefix(line, "diff --git ") {
			fields := strings.Fields(line)
			if len(fields) >= 4 {
				return strings.TrimPrefix(fields[3], "b/")
			}
		}
	}
	return ""
}

// isSkippable reports whether a section carries no reviewable head-side
// content (pure deletion, binary, mode-only change).
func (s fileSection) isSkippable() bool {
	return s.path == "" || s.deleted ||
		strings.Contains(s.text, "Binary files") ||
		!strings.Contains(s.text, "@@")
}

// render turns a section into the prompt block for its file: the diff
// hunk(s), plus the full numbered HEAD file when it's small enough —
// cheap context that saves the agent tool calls.
func (s fileSection) render(repoRoot string, maxFullFileLines int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "### %s\n", s.path)
	full, total, ok := readHeadFile(repoRoot, s.path)
	if ok && total <= maxFullFileLines {
		fmt.Fprintf(&b, "Full file at HEAD (%d lines):\n%s\n", total, full)
	}
	b.WriteString("Diff (changed lines):\n")
	b.WriteString(s.text)
	return b.String()
}

// readHeadFile returns the numbered file content and its line count.
// The working tree is the head revision during a scan.
func readHeadFile(repoRoot, rel string) (numbered string, total int, ok bool) {
	clean := filepath.Clean(filepath.FromSlash(rel))
	if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return "", 0, false
	}
	data, err := os.ReadFile(filepath.Join(repoRoot, clean))
	if err != nil || len(data) > 1<<20 {
		return "", 0, false
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	var b strings.Builder
	for i, l := range lines {
		fmt.Fprintf(&b, "%d|%s\n", i+1, l)
	}
	return b.String(), len(lines), true
}

// chunk is a group of rendered file blocks handed to one agent task.
type chunk struct {
	blocks []string
	size   int
}

// packChunks greedily groups rendered blocks under byteBudget,
// preserving input order (git's sorted paths → deterministic chunks).
// A single block larger than the budget still gets its own chunk —
// the model's context is the real limit; we don't truncate diffs.
func packChunks(blocks []string, byteBudget int) []chunk {
	var out []chunk
	var cur chunk
	for _, blk := range blocks {
		n := len(blk)
		if cur.size > 0 && cur.size+n > byteBudget {
			out = append(out, cur)
			cur = chunk{}
		}
		cur.blocks = append(cur.blocks, blk)
		cur.size += n
	}
	if len(cur.blocks) > 0 {
		out = append(out, cur)
	}
	return out
}

// taskPrompt frames one chunk for one skill.
func taskPrompt(skill Skill, blocks []string, totalFiles int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are the %q reviewer (%s).\n\n", skill.Name, skill.Description)
	fmt.Fprintf(&b, "Review the pull-request changes below — %d file(s) in this chunk of %d total changed file(s).\n\n", len(blocks), totalFiles)
	for _, blk := range blocks {
		b.WriteString(blk)
		b.WriteString("\n")
	}
	b.WriteString("Use your read-only tools to inspect surrounding code when a finding needs verification. Cite NEW-file line numbers only.")
	return b.String()
}

// matchAny reports whether path matches any glob (doublestar).
func matchAny(patterns []string, path string) bool {
	for _, p := range patterns {
		if ok, err := doublestar.Match(p, path); err == nil && ok {
			return true
		}
	}
	return false
}

// notesFor joins instruction texts whose glob matches path.
func notesFor(notes []PathNote, path string) string {
	var lines []string
	for _, n := range notes {
		if ok, err := doublestar.Match(n.Glob, path); err == nil && ok {
			lines = append(lines, "- "+n.Text)
		}
	}
	return strings.Join(lines, "\n")
}
