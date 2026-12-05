package review

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// ToolExecutor runs the agent's read-only tools against the repo
// checkout. Every path resolves inside root — the agent cannot escape
// the repo, follow symlinks out, or write anything.
type ToolExecutor struct {
	root string
}

// NewToolExecutor roots the tool sandbox at dir.
func NewToolExecutor(dir string) *ToolExecutor {
	return &ToolExecutor{root: dir}
}

// execDirs are skipped during file walks — VCS, deps, build output.
var execSkipDirs = map[string]bool{
	".git": true, "vendor": true, "node_modules": true,
	"dist": true, "build": true, "target": true, ".idea": true, ".vscode": true,
}

const (
	maxFileReadBytes = 1 << 20 // 1MB
	maxFileReadLines = 400     // default window when no range given
	maxGrepResults   = 100
	maxListEntries   = 500
	maxToolOutput    = 64 << 10 // 64KB cap on any tool result
)

// Execute dispatches a tool call by name. Returns (output, error); on
// error the output still carries a readable message for the model.
func (e *ToolExecutor) Execute(_ context.Context, name string, args map[string]any) (string, error) {
	switch name {
	case "read_file":
		return e.readFile(args)
	case "grep":
		return e.grep(args)
	case "list_files":
		return e.listFiles(args)
	default:
		return "", fmt.Errorf("unknown tool %q — available: read_file, grep, list_files", name)
	}
}

// safePath resolves a repo-relative path inside root, rejecting
// absolute paths, .. escapes, and symlink escapes.
func (e *ToolExecutor) safePath(rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", fmt.Errorf("empty path")
	}
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("path %q must be repo-relative", rel)
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes the repository", rel)
	}
	full := filepath.Join(e.root, clean)
	// Symlink check: resolve both sides, require containment.
	resolved, err := filepath.EvalSymlinks(full)
	rootResolved, rerr := filepath.EvalSymlinks(e.root)
	if err == nil && rerr == nil {
		if resolved != rootResolved && !strings.HasPrefix(resolved, rootResolved+string(filepath.Separator)) {
			return "", fmt.Errorf("path %q resolves outside the repository", rel)
		}
	}
	return full, nil
}

// readFile returns numbered lines "N|text" for a file, optionally
// windowed by start_line/end_line (1-based inclusive).
func (e *ToolExecutor) readFile(args map[string]any) (string, error) {
	path, err := e.safePath(strArg(args, "path"))
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("cannot stat %s: %w", strArg(args, "path"), err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s is a directory — use list_files", strArg(args, "path"))
	}
	if info.Size() > maxFileReadBytes {
		return "", fmt.Errorf("%s is %d bytes (max %d) — use grep to find the region", strArg(args, "path"), info.Size(), maxFileReadBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("cannot read %s: %w", strArg(args, "path"), err)
	}
	if isBinary(data) {
		return "", fmt.Errorf("%s looks binary", strArg(args, "path"))
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	// Drop the phantom empty line from a trailing newline.
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	start, end := 1, len(lines)
	_, hasStart := intArg(args, "start_line")
	_, hasEnd := intArg(args, "end_line")
	if s, ok := intArg(args, "start_line"); ok && s > 0 {
		start = s
	}
	if en, ok := intArg(args, "end_line"); ok && en > 0 {
		end = en
	}
	// Unbounded reads get a default window; explicit ranges are honored.
	if !hasStart && !hasEnd && end-start+1 > maxFileReadLines {
		end = start + maxFileReadLines - 1
	}
	if start > len(lines) {
		return "", fmt.Errorf("start_line %d beyond EOF (%d lines)", start, len(lines))
	}
	if end > len(lines) {
		end = len(lines)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%d lines total; showing %d-%d)\n", strArg(args, "path"), len(lines), start, end)
	for i := start; i <= end; i++ {
		fmt.Fprintf(&b, "%d|%s\n", i, lines[i-1])
	}
	return capOutput(b.String()), nil
}

// grep is a bounded regexp search over the repo (skips vendored/binary).
func (e *ToolExecutor) grep(args map[string]any) (string, error) {
	pattern := strArg(args, "pattern")
	if pattern == "" {
		return "", fmt.Errorf("grep requires a pattern")
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "", fmt.Errorf("bad regexp %q: %w", pattern, err)
	}
	sub, err := e.safePath(strArgDefault(args, "path", "."))
	if err != nil {
		return "", err
	}
	maxResults := maxGrepResults
	if m, ok := intArg(args, "max_results"); ok && m > 0 && m < 1000 {
		maxResults = m
	}
	var hits []string
	err = filepath.WalkDir(sub, func(p string, d fs.DirEntry, err error) error {
		if err != nil || len(hits) >= maxResults {
			return err
		}
		if d.IsDir() {
			if p != sub && execSkipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > maxFileReadBytes || info.Size() == 0 {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil || isBinary(data) {
			return nil
		}
		rel, _ := filepath.Rel(e.root, p)
		for i, line := range strings.Split(string(data), "\n") {
			if re.MatchString(line) {
				hits = append(hits, fmt.Sprintf("%s:%d:%s", filepath.ToSlash(rel), i+1, strings.TrimRight(line, "\r")))
				if len(hits) >= maxResults {
					return filepath.SkipAll
				}
			}
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("grep failed: %w", err)
	}
	if len(hits) == 0 {
		return fmt.Sprintf("no matches for /%s/", pattern), nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d match(es) for /%s/ (first %d shown)\n", len(hits), pattern, len(hits))
	for _, h := range hits {
		b.WriteString(h)
		b.WriteByte('\n')
	}
	return capOutput(b.String()), nil
}

// listFiles lists repo-relative paths under dir (default "."), skipping
// vendored/build dirs. Output is sorted for stable prompts.
func (e *ToolExecutor) listFiles(args map[string]any) (string, error) {
	sub, err := e.safePath(strArgDefault(args, "dir", "."))
	if err != nil {
		return "", err
	}
	var files []string
	err = filepath.WalkDir(sub, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != sub && execSkipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, _ := filepath.Rel(e.root, p)
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("list failed: %w", err)
	}
	sort.Strings(files)
	var b strings.Builder
	shown := files
	truncated := false
	if len(files) > maxListEntries {
		shown = files[:maxListEntries]
		truncated = true
	}
	for _, f := range shown {
		b.WriteString(f)
		b.WriteByte('\n')
	}
	if truncated {
		fmt.Fprintf(&b, "... and %d more\n", len(files)-maxListEntries)
	}
	return capOutput(b.String()), nil
}

func isBinary(data []byte) bool {
	if len(data) > 8000 {
		data = data[:8000]
	}
	for _, c := range data {
		if c == 0 {
			return true
		}
	}
	return false
}

func capOutput(s string) string {
	if len(s) <= maxToolOutput {
		return s
	}
	return s[:maxToolOutput] + "\n... [output truncated]"
}

func strArg(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return v
	}
	return ""
}

func strArgDefault(args map[string]any, key, def string) string {
	if v := strArg(args, key); v != "" {
		return v
	}
	return def
}

func intArg(args map[string]any, key string) (int, bool) {
	switch v := args[key].(type) {
	case float64:
		return int(v), true
	case int:
		return v, true
	}
	return 0, false
}
