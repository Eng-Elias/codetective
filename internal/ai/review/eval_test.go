package review

// Live-model eval suite: fixture diffs with planted bugs, asserting the
// agent finds them at an agreed recall rate. CI never runs this — it
// needs a real LLM endpoint. Enable with:
//
//	CODETECTIVE_EVAL=1 CODETECTIVE_EVAL_BASE_URL=http://localhost:11434/v1 \
//	  CODETECTIVE_EVAL_MODEL=qwen2.5-coder go test ./internal/ai/review/ -run Eval -v
//
// Deterministic coverage (mock-server tests) lives in agent_test.go and
// review_test.go; this file is the recall/precision harness for prompt
// and skill tuning.

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Eng-Elias/codetective/internal/ai"
	"github.com/Eng-Elias/codetective/internal/diff"
)

type evalCase struct {
	name        string
	skill       string // skill ID to run ("" = all)
	file        string // repo-relative path the bug lives in
	code        string // full file content at HEAD
	diffText    string // unified diff for the PR
	diffMap     diff.Map
	wantLine    int    // planted-bug line (NEW side)
	wantHint    string // substring expected in some finding message/snippet
	minFindings int    // sanity floor
}

// evalCases are miniature fixture PRs — one planted bug each, plus one
// clean control. Keep diffs small; the eval measures recall, not speed.
var evalCases = []evalCase{
	{
		name:  "security-command-injection",
		skill: "security",
		file:  "handler.go",
		code: `package app

import (
	"fmt"
	"os/exec"
)

func Run(userInput string) {
	cmd := exec.Command("sh", "-c", userInput)
	out, _ := cmd.CombinedOutput()
	fmt.Println(string(out))
}
`,
		diffText: `diff --git a/handler.go b/handler.go
index 111..222 100644
--- a/handler.go
+++ b/handler.go
@@ -1,5 +1,11 @@
 package app
 
+import (
+	"fmt"
+	"os/exec"
+)
+
 func Run(userInput string) {
+	cmd := exec.Command("sh", "-c", userInput)
+	out, _ := cmd.CombinedOutput()
+	fmt.Println(string(out))
 }
`,
		diffMap:     diff.Map{"handler.go": {{Start: 4, End: 10}}},
		wantLine:    9,
		wantHint:    "exec",
		minFindings: 1,
	},
	{
		name:  "performance-n-plus-one",
		skill: "performance",
		file:  "report.go",
		code: `package app

import "database/sql"

func Names(db *sql.DB, ids []int) []string {
	var out []string
	for _, id := range ids {
		var name string
		_ = db.QueryRow("SELECT name FROM users WHERE id = ?", id).Scan(&name)
		out = append(out, name)
	}
	return out
}
`,
		diffText: `diff --git a/report.go b/report.go
index 333..444 100644
--- a/report.go
+++ b/report.go
@@ -1,3 +1,14 @@
 package app
 
+import "database/sql"
+
+func Names(db *sql.DB, ids []int) []string {
+	var out []string
+	for _, id := range ids {
+		var name string
+		_ = db.QueryRow("SELECT name FROM users WHERE id = ?", id).Scan(&name)
+		out = append(out, name)
+	}
+	return out
+}
`,
		diffMap:     diff.Map{"report.go": {{Start: 3, End: 13}}},
		wantLine:    9,
		wantHint:    "query",
		minFindings: 1,
	},
	{
		name:  "correctness-nil-deref",
		skill: "correctness",
		file:  "parse.go",
		code: `package app

func First(ss []string) string {
	return ss[0]
}

func Len(m map[string]int) int {
	return len(m) + 1
}
`,
		diffText: `diff --git a/parse.go b/parse.go
index 555..666 100644
--- a/parse.go
+++ b/parse.go
@@ -1,3 +1,9 @@
 package app
 
+func First(ss []string) string {
+	return ss[0]
+}
+
 func Len(m map[string]int) int {
-	return len(m)
+	return len(m) + 1
 }
`,
		diffMap:     diff.Map{"parse.go": {{Start: 3, End: 5}, {Start: 9, End: 9}}},
		wantLine:    4,
		wantHint:    "",
		minFindings: 1,
	},
	{
		name:  "clean-control",
		skill: "security",
		file:  "safe.go",
		code: `package app

import "fmt"

func Greet(name string) string {
	return fmt.Sprintf("hello %s", name)
}
`,
		diffText: `diff --git a/safe.go b/safe.go
index 777..888 100644
--- a/safe.go
+++ b/safe.go
@@ -1,3 +1,7 @@
 package app
 
+import "fmt"
+
 func Greet(name string) string {
-	return "hello"
+	return fmt.Sprintf("hello %s", name)
 }
`,
		diffMap:     diff.Map{"safe.go": {{Start: 3, End: 7}}},
		wantLine:    0, // no bug expected
		wantHint:    "",
		minFindings: 0,
	},
}

func TestEvalReviewRecall(t *testing.T) {
	if os.Getenv("CODETECTIVE_EVAL") == "" {
		t.Skip("live-model eval — set CODETECTIVE_EVAL=1 plus endpoint env to run")
	}
	base := os.Getenv("CODETECTIVE_EVAL_BASE_URL")
	modelName := os.Getenv("CODETECTIVE_EVAL_MODEL")
	if base == "" || modelName == "" {
		t.Fatal("CODETECTIVE_EVAL_BASE_URL and CODETECTIVE_EVAL_MODEL required")
	}
	provider := os.Getenv("CODETECTIVE_EVAL_PROVIDER")
	if provider == "" {
		provider = ai.ProviderOpenAICompat
	}
	client, err := ai.NewClient(ai.Settings{
		Provider:  provider,
		BaseURL:   base,
		APIKey:    os.Getenv("CODETECTIVE_EVAL_API_KEY"),
		Model:     modelName,
		Timeout:   120 * time.Second,
		MaxTokens: 4096,
	})
	if err != nil {
		t.Fatal(err)
	}

	allSkills, err := LoadBuiltin()
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range evalCases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, root, tc.file, tc.code)

			skills := allSkills
			if tc.skill != "" {
				var one []Skill
				for _, s := range allSkills {
					if s.ID == tc.skill {
						one = append(one, s)
					}
				}
				skills = one
			}

			res, err := Review(context.Background(), Options{
				Client:      client,
				RepoRoot:    root,
				DiffText:    tc.diffText,
				DiffMap:     tc.diffMap,
				Skills:      skills,
				Concurrency: 2,
			})
			if err != nil {
				t.Fatalf("Review: %v", err)
			}
			t.Logf("%s: %d findings (tasks %d/%d ok, %d failed)", tc.name, len(res.Findings), res.Completed, res.Tasks, res.Failed)
			for _, f := range res.Findings {
				t.Logf("  %s:%d [%s/%s] %s", f.Path, f.Line, f.Severity, f.Category, f.Message)
			}
			if len(res.Findings) < tc.minFindings {
				t.Fatalf("got %d findings, want ≥%d", len(res.Findings), tc.minFindings)
			}
			if tc.wantLine == 0 {
				return // clean control — nothing more to assert
			}
			// Recall: some finding on the planted line (or file-level)
			// whose text hints at the bug class.
			hit := false
			for _, f := range res.Findings {
				if f.Path != tc.file {
					continue
				}
				if tc.wantHint != "" &&
					!strings.Contains(strings.ToLower(f.Message+f.Snippet), strings.ToLower(tc.wantHint)) {
					continue
				}
				if f.Line == tc.wantLine || f.Line == 0 {
					hit = true
					break
				}
			}
			if !hit {
				t.Errorf("no finding near planted bug at %s:%d (hint %q)", tc.file, tc.wantLine, tc.wantHint)
			}
		})
	}
}
