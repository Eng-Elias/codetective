package review

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testDiff = `diff --git a/main.go b/main.go
index 111..222 100644
--- a/main.go
+++ b/main.go
@@ -1,5 +1,6 @@
 package main
 
+import "os"
 func main() {
-	println("hi")
+	println(os.Args[0])
 }
diff --git a/pkg/util.go b/pkg/util.go
index 333..444 100644
--- a/pkg/util.go
+++ b/pkg/util.go
@@ -1,3 +1,4 @@
 package pkg
 
+// Add sums two ints.
 func Add(a, b int) int { return a + b }
diff --git a/deleted.go b/deleted.go
deleted file mode 100644
index 555..000
--- a/deleted.go
+++ /dev/null
@@ -1,2 +0,0 @@
-package main
-func gone() {}
`

func TestSplitSections(t *testing.T) {
	secs := splitSections(testDiff)
	if len(secs) != 3 {
		t.Fatalf("got %d sections, want 3", len(secs))
	}
	if secs[0].path != "main.go" || secs[1].path != "pkg/util.go" {
		t.Fatalf("paths = %q, %q, %q", secs[0].path, secs[1].path, secs[2].path)
	}
	if !secs[2].deleted || secs[2].path != "" {
		t.Errorf("deleted section: path=%q deleted=%v", secs[2].path, secs[2].deleted)
	}
}

func TestIsSkippable(t *testing.T) {
	secs := splitSections(testDiff)
	if secs[0].isSkippable() || secs[1].isSkippable() {
		t.Error("real sections should not be skippable")
	}
	if !secs[2].isSkippable() {
		t.Error("deleted section should be skippable")
	}
	// mode-only change: no @@ hunk
	modeOnly := fileSection{path: "x.go", text: "diff --git a/x.go b/x.go\nold mode 100644\nnew mode 100755\n"}
	if !modeOnly.isSkippable() {
		t.Error("mode-only section should be skippable")
	}
}

func TestRenderIncludesFullFile(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	secs := splitSections(testDiff)
	rendered := secs[0].render(root, 400)
	if !strings.Contains(rendered, "Full file at HEAD") || !strings.Contains(rendered, "3|func main()") {
		t.Errorf("render missing full file:\n%s", rendered)
	}
	if !strings.Contains(rendered, "Diff (changed lines):") {
		t.Error("render missing diff section")
	}
	// large maxFullFileLines=0 disables? No — withDefaults handles; test small file excluded when limit tiny
	rendered = secs[0].render(root, 2) // file has 3 lines > 2 → diff only
	if strings.Contains(rendered, "Full file at HEAD") {
		t.Error("full file should be omitted over line limit")
	}
}

func TestPackChunks(t *testing.T) {
	blocks := []string{"aaa", "bbb", "ccc", "ddd"}
	chunks := packChunks(blocks, 7) // "aaa"+"bbb"=6, +"ccc"=9>7 → [aaa bbb][ccc ddd]? ccc+ddd=6
	if len(chunks) != 2 {
		t.Fatalf("got %d chunks, want 2: %+v", len(chunks), chunks)
	}
	if len(chunks[0].blocks) != 2 || len(chunks[1].blocks) != 2 {
		t.Fatalf("chunk sizes = %d, %d", len(chunks[0].blocks), len(chunks[1].blocks))
	}
	// order preserved
	if chunks[0].blocks[0] != "aaa" || chunks[1].blocks[1] != "ddd" {
		t.Error("chunk order not preserved")
	}
	// oversized single block still gets a chunk
	big := packChunks([]string{strings.Repeat("x", 100)}, 10)
	if len(big) != 1 || big[0].size != 100 {
		t.Fatalf("oversized block: %+v", big)
	}
}

func TestTaskPrompt(t *testing.T) {
	skill := Skill{ID: "security", Name: "Security", Description: "finds vulns"}
	p := taskPrompt(skill, []string{"### a.go\ndiff..."}, 5)
	for _, want := range []string{"Security", "finds vulns", "### a.go", "1 file(s)", "5 total"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt missing %q:\n%s", want, p)
		}
	}
}

func TestMatchAnyAndNotesFor(t *testing.T) {
	if !matchAny([]string{"docs/**"}, "docs/guide.md") {
		t.Error("docs/** should match docs/guide.md")
	}
	if matchAny([]string{"docs/**"}, "src/docs/x.go") {
		t.Error("docs/** should not match src/docs/x.go")
	}
	if matchAny(nil, "anything.go") {
		t.Error("nil patterns match nothing")
	}

	notes := []PathNote{
		{Glob: "src/auth/**", Text: "focus on auth bypass"},
		{Glob: "src/**", Text: "general src guidance"},
		{Glob: "docs/**", Text: "never matches"},
	}
	got := notesFor(notes, "src/auth/session.go")
	for _, want := range []string{"focus on auth bypass", "general src guidance"} {
		if !strings.Contains(got, want) {
			t.Errorf("notesFor missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "never matches") {
		t.Error("non-matching glob leaked into notes")
	}
	if notesFor(notes, "README.md") != "" {
		t.Error("no-match path should yield empty notes")
	}
}
