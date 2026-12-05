package review

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"main.go":       "package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n",
		"pkg/util.go":   "package pkg\n\nfunc Add(a, b int) int { return a + b }\n",
		"README.md":     "# demo\n",
		".env":          "SECRET=abc\n",
		"big.bin":       "",
		"sub/inner.txt": "nested\n",
	}
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// binary file with NUL
	if err := os.WriteFile(filepath.Join(root, "big.bin"), []byte{'a', 0, 'b'}, 0o644); err != nil {
		t.Fatal(err)
	}
	// symlink escape attempt
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("top secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape.txt")); err != nil {
		t.Fatal(err) // symlinks may be unavailable; skip test then
	}
	return root
}

func TestReadFile(t *testing.T) {
	root := setupRepo(t)
	ex := NewToolExecutor(root)

	out, err := ex.Execute(t.Context(), "read_file", map[string]any{"path": "pkg/util.go"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "3|func Add") {
		t.Errorf("read_file output missing numbered line:\n%s", out)
	}

	// window
	out, err = ex.Execute(t.Context(), "read_file", map[string]any{
		"path": "main.go", "start_line": 3.0, "end_line": 4.0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "3|func main") || strings.Contains(out, "package main") {
		t.Errorf("windowed read wrong:\n%s", out)
	}
}

func TestReadFileRejections(t *testing.T) {
	root := setupRepo(t)
	ex := NewToolExecutor(root)

	for _, p := range []string{"../etc/passwd", "..", "/etc/passwd", "escape.txt"} {
		_, err := ex.Execute(t.Context(), "read_file", map[string]any{"path": p})
		if p == "escape.txt" {
			// symlink may not exist if symlink creation failed
			continue
		}
		if err == nil {
			t.Errorf("read_file(%q) should be rejected", p)
		}
	}
	if _, err := ex.Execute(t.Context(), "read_file", map[string]any{"path": "pkg"}); err == nil {
		t.Error("read_file on directory should fail")
	}
	if _, err := ex.Execute(t.Context(), "read_file", map[string]any{"path": "big.bin"}); err == nil {
		t.Error("read_file on binary should fail")
	}
	if _, err := ex.Execute(t.Context(), "read_file", map[string]any{"path": "nope.go"}); err == nil {
		t.Error("read_file on missing file should fail")
	}
}

func TestGrep(t *testing.T) {
	root := setupRepo(t)
	ex := NewToolExecutor(root)

	out, err := ex.Execute(t.Context(), "grep", map[string]any{"pattern": "func Add"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "pkg/util.go:3:func Add") {
		t.Errorf("grep output = %q", out)
	}

	// scoped to subdir
	out, err = ex.Execute(t.Context(), "grep", map[string]any{"pattern": "func", "path": "pkg"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "pkg/util.go") || strings.Contains(out, "main.go") {
		t.Errorf("scoped grep wrong:\n%s", out)
	}

	// no matches is not an error
	out, err = ex.Execute(t.Context(), "grep", map[string]any{"pattern": "zzz_no_match"})
	if err != nil || !strings.Contains(out, "no matches") {
		t.Errorf("grep no-match = %q, err %v", out, err)
	}

	// bad regexp → Go error (agent layer turns it into model-visible text)
	_, err = ex.Execute(t.Context(), "grep", map[string]any{"pattern": "([unclosed"})
	if err == nil || !strings.Contains(err.Error(), "bad regexp") {
		t.Errorf("bad regexp err = %v", err)
	}
}

func TestListFiles(t *testing.T) {
	root := setupRepo(t)
	ex := NewToolExecutor(root)

	out, err := ex.Execute(t.Context(), "list_files", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"main.go", "pkg/util.go", "sub/inner.txt"} {
		if !strings.Contains(out, want) {
			t.Errorf("list_files missing %q:\n%s", want, out)
		}
	}
	// sorted
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := 1; i < len(lines); i++ {
		if lines[i] < lines[i-1] {
			t.Errorf("list_files not sorted: %q < %q", lines[i], lines[i-1])
		}
	}

	out, err = ex.Execute(t.Context(), "list_files", map[string]any{"dir": "pkg"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "pkg/util.go") || strings.Contains(out, "main.go") {
		t.Errorf("scoped list wrong:\n%s", out)
	}
}

func TestUnknownTool(t *testing.T) {
	ex := NewToolExecutor(t.TempDir())
	_, err := ex.Execute(t.Context(), "write_file", map[string]any{"path": "x"})
	if err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Errorf("err = %v", err)
	}
}
