package patch

import (
	"errors"
	"strings"
	"testing"
)

func mustParse(t *testing.T, s string) []FilePatch {
	t.Helper()
	fps, err := ParseUnified(s)
	if err != nil {
		t.Fatalf("ParseUnified: %v\ninput:\n%s", err, s)
	}
	return fps
}

func TestParseGitStyleDiff(t *testing.T) {
	d := `diff --git a/internal/x.go b/internal/x.go
index 1111111..2222222 100644
--- a/internal/x.go
+++ b/internal/x.go
@@ -10,3 +10,4 @@ func Foo() {
 context one
-old line
+new line
+added line
 context two
`
	fps := mustParse(t, d)
	if len(fps) != 1 {
		t.Fatalf("want 1 file patch, got %d", len(fps))
	}
	fp := fps[0]
	if fp.Path() != "internal/x.go" {
		t.Fatalf("path = %q", fp.Path())
	}
	if len(fp.Hunks) != 1 {
		t.Fatalf("hunks = %d", len(fp.Hunks))
	}
	h := fp.Hunks[0]
	if h.OldStart != 10 || h.OldCount != 3 || h.NewStart != 10 || h.NewCount != 4 {
		t.Fatalf("bad hunk header: %+v", h)
	}
	if got := h.OldImage(); strings.Join(got, "|") != "context one|old line|context two" {
		t.Fatalf("OldImage = %q", got)
	}
	if got := h.NewImage(); strings.Join(got, "|") != "context one|new line|added line|context two" {
		t.Fatalf("NewImage = %q", got)
	}
}

func TestParseBareDiffNoGitHeader(t *testing.T) {
	d := `--- a/foo.py
+++ b/foo.py
@@ -1,2 +1,2 @@
-a = 1
+a = 2
 b = 3
`
	fps := mustParse(t, d)
	if fps[0].Path() != "foo.py" {
		t.Fatalf("path = %q", fps[0].Path())
	}
}

func TestParseToleratesProseAndFences(t *testing.T) {
	d := "Here is the fix you asked for:\n\n```diff\n" +
		"--- a/x.go\n+++ b/x.go\n@@ -1 +1 @@\n-a\n+b\n" +
		"```\nHope that helps!"
	fps := mustParse(t, d)
	if len(fps) != 1 || fps[0].Path() != "x.go" {
		t.Fatalf("fps = %+v", fps)
	}
}

func TestParseMultipleFiles(t *testing.T) {
	d := `diff --git a/one.go b/one.go
--- a/one.go
+++ b/one.go
@@ -1 +1 @@
-x
+y
diff --git a/two.go b/two.go
--- a/two.go
+++ b/two.go
@@ -5 +5 @@
-p
+q
`
	fps := mustParse(t, d)
	if len(fps) != 2 {
		t.Fatalf("want 2 patches, got %d", len(fps))
	}
	if fps[0].Path() != "one.go" || fps[1].Path() != "two.go" {
		t.Fatalf("paths = %q, %q", fps[0].Path(), fps[1].Path())
	}
}

// A removed line "-- note" renders as "--- note" — must not be read as
// a file header while the hunk's declared counts are unsatisfied.
func TestParseDashDashAmbiguity(t *testing.T) {
	d := `--- a/x.go
+++ b/x.go
@@ -1,2 +1,2 @@
--- this is a removed line starting with --
+++ this is an added line starting with ++
 tail
`
	fps := mustParse(t, d)
	if len(fps) != 1 {
		t.Fatalf("want 1 patch, got %d: %+v", len(fps), fps)
	}
	fp := fps[0]
	if fp.Path() != "x.go" {
		t.Fatalf("path = %q (---/+++ inside hunk misparsed?)", fp.Path())
	}
	h := fp.Hunks[0]
	if len(h.Lines) != 3 {
		t.Fatalf("hunk lines = %d, want 3: %q", len(h.Lines), h.Lines)
	}
}

func TestParseNewAndDeleteFiles(t *testing.T) {
	d := `diff --git a/new.go b/new.go
new file mode 100644
--- /dev/null
+++ b/new.go
@@ -0,0 +1,2 @@
+package x
+
diff --git a/old.go b/old.go
deleted file mode 100644
--- a/old.go
+++ /dev/null
@@ -1,2 +0,0 @@
-gone
-also gone
`
	fps := mustParse(t, d)
	if len(fps) != 2 {
		t.Fatalf("want 2 patches, got %d", len(fps))
	}
	if !fps[0].IsNew() || fps[0].Path() != "new.go" {
		t.Fatalf("new-file patch wrong: %+v", fps[0])
	}
	if !fps[1].IsDelete() || fps[1].Path() != "old.go" {
		t.Fatalf("delete patch wrong: %+v", fps[1])
	}
}

func TestParseNoDiff(t *testing.T) {
	if _, err := ParseUnified("just some prose, no diff here"); err == nil {
		t.Fatal("expected error")
	}
}

func TestApplyExact(t *testing.T) {
	lines := []string{"a", "b", "c", "d", "e"}
	d := `--- a/f.txt
+++ b/f.txt
@@ -2,3 +2,3 @@
 b
-c
+C
 d
`
	fps := mustParse(t, d)
	out, err := ApplyToLines(lines, fps[0], MaxFuzz)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if strings.Join(out, ",") != "a,b,C,d,e" {
		t.Fatalf("out = %v", out)
	}
}

func TestApplyFuzzyDrift(t *testing.T) {
	// Hunk claims line 2 but content actually sits at line 4.
	lines := []string{"a", "x", "y", "b", "c", "d", "e"}
	d := `--- a/f.txt
+++ b/f.txt
@@ -2,3 +2,3 @@
 b
-c
+C
 d
`
	fps := mustParse(t, d)
	out, err := ApplyToLines(lines, fps[0], MaxFuzz)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if strings.Join(out, ",") != "a,x,y,b,C,d,e" {
		t.Fatalf("out = %v", out)
	}
}

func TestApplyStaleFailsLoudly(t *testing.T) {
	lines := []string{"a", "b", "DIFFERENT", "d", "e"}
	d := `--- a/f.txt
+++ b/f.txt
@@ -2,3 +2,3 @@
 b
-c
+C
 d
`
	fps := mustParse(t, d)
	_, err := ApplyToLines(lines, fps[0], MaxFuzz)
	if err == nil {
		t.Fatal("expected stale-context error")
	}
	var ae *ApplyError
	if !errors.As(err, &ae) {
		t.Fatalf("err type = %T", err)
	}
}

func TestApplyAmbiguousFailsLoudly(t *testing.T) {
	// Same 3-line context appears twice within fuzz range.
	lines := []string{"b", "c", "d", "x", "b", "c", "d", "y"}
	d := `--- a/f.txt
+++ b/f.txt
@@ -1,3 +1,3 @@
 b
-c
+C
 d
`
	fps := mustParse(t, d)
	_, err := ApplyToLines(lines, fps[0], MaxFuzz)
	if err == nil {
		t.Fatal("expected ambiguous error")
	}
	if !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("err = %v", err)
	}
}

func TestApplyMultiHunk(t *testing.T) {
	lines := []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10"}
	d := `--- a/f.txt
+++ b/f.txt
@@ -2,3 +2,3 @@
 2
-3
+three
 4
@@ -8,3 +8,3 @@
 8
-9
+nine
 10
`
	fps := mustParse(t, d)
	out, err := ApplyToLines(lines, fps[0], MaxFuzz)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	want := "1,2,three,4,5,6,7,8,nine,10"
	if strings.Join(out, ",") != want {
		t.Fatalf("out = %v", out)
	}
}

func TestApplyInsertion(t *testing.T) {
	lines := []string{"a", "b", "c"}
	d := `--- a/f.txt
+++ b/f.txt
@@ -1,0 +2,2 @@
+x
+y
`
	fps := mustParse(t, d)
	out, err := ApplyToLines(lines, fps[0], MaxFuzz)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	// "-1,0" = insert after line 1 → a,x,y,b,c
	if strings.Join(out, ",") != "a,x,y,b,c" {
		t.Fatalf("out = %v", out)
	}
}

func TestApplyPureContextReplacementWholeLine(t *testing.T) {
	// Whole-line replacement: old image is just the removed line(s).
	lines := []string{"keep", "bad()", "keep2"}
	d := `--- a/f.txt
+++ b/f.txt
@@ -2 +2 @@
-bad()
+good()
`
	fps := mustParse(t, d)
	out, err := ApplyToLines(lines, fps[0], MaxFuzz)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if strings.Join(out, ",") != "keep,good(),keep2" {
		t.Fatalf("out = %v", out)
	}
}

func TestApplyTrailingWhitespaceDrift(t *testing.T) {
	lines := []string{"b   ", "c", "d"}
	d := `--- a/f.txt
+++ b/f.txt
@@ -1,3 +1,3 @@
 b
-c
+C
 d
`
	fps := mustParse(t, d)
	out, err := ApplyToLines(lines, fps[0], MaxFuzz)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if out[1] != "C" {
		t.Fatalf("out = %v", out)
	}
}

func TestSplitJoinLines(t *testing.T) {
	ls := SplitLines([]byte("a\nb\n"))
	if len(ls) != 2 || ls[0] != "a" || ls[1] != "b" {
		t.Fatalf("split = %v", ls)
	}
	if !HasTrailingNewline([]byte("a\n")) || HasTrailingNewline([]byte("a")) {
		t.Fatal("trailing newline detection wrong")
	}
	if string(JoinLines(ls, true)) != "a\nb\n" {
		t.Fatalf("join = %q", JoinLines(ls, true))
	}
	if string(JoinLines(ls, false)) != "a\nb" {
		t.Fatalf("join nonl = %q", JoinLines(ls, false))
	}
}

