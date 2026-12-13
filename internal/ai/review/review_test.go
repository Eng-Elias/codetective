package review

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Eng-Elias/codetective/internal/ai"
	"github.com/Eng-Elias/codetective/internal/diff"
	"github.com/Eng-Elias/codetective/internal/model"
)

// reviewDiff is a small synthetic PR diff: main.go gains an exec call,
// util.go gains a comment.
const reviewDiff = `diff --git a/main.go b/main.go
index 111..222 100644
--- a/main.go
+++ b/main.go
@@ -1,5 +1,7 @@
 package main
 
+import "os/exec"
+
 func main() {
-	println("hi")
+	cmd := exec.Command("sh", "-c", os.Args[1])
+	_ = cmd.Run()
 }
diff --git a/pkg/util.go b/pkg/util.go
index 333..444 100644
--- a/pkg/util.go
+++ b/pkg/util.go
@@ -1,3 +1,4 @@
 package pkg
 
+// Add sums two ints.
 func Add(a, b int) int { return a + b }
`

// reviewDiffMap mirrors the added-side lines (unified=0 semantics):
// main.go: import at 3, blank 4? — approximate added lines 3-4 and 7-8;
// util.go: comment at 3.
var reviewDiffMap = diff.Map{
	"main.go":     {{Start: 3, End: 4}, {Start: 7, End: 8}},
	"pkg/util.go": {{Start: 3, End: 3}},
}

func testSkill(id string, cat model.Category) Skill {
	return Skill{ID: id, Name: id, Description: id + " lens", SystemPrompt: "persona " + id, Category: cat}
}

func staticLLM(t *testing.T, body string, mutate func(*ai.Settings)) (*ai.Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "chatcmpl-test",
			"model": "test-model",
			"choices": []map[string]any{{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": body},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 20, "total_tokens": 120},
		})
	}))
	t.Cleanup(srv.Close)
	s := ai.Settings{Provider: ai.ProviderOpenAICompat, BaseURL: srv.URL, APIKey: "k", Model: "m", Timeout: 5 * time.Second, MaxTokens: 2048}
	if mutate != nil {
		mutate(&s)
	}
	client, err := ai.NewClient(s)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return client, srv
}

func TestReviewEndToEnd(t *testing.T) {
	root := t.TempDir()
	// files exist so render can include them (small → full file)
	writeFile(t, root, "main.go", "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(1) }\n")
	writeFile(t, root, "pkg/util.go", "package pkg\n\nfunc Add(a, b int) int { return a + b }\n")

	body := `{"findings":[
		{"path":"main.go","line":7,"severity":"critical","category":"security","message":"command injection via os.Args","suggestion":"avoid shell"},
		{"path":"main.go","line":50,"severity":"low","message":"far-off line → file-level"},
		{"path":"ghost.go","line":1,"severity":"high","message":"hallucinated file"},
		{"path":"pkg/util.go","line":3,"severity":"info","message":"fine"}
	]}`
	client, _ := staticLLM(t, body, nil)

	res, err := Review(context.Background(), Options{
		Client:      client,
		RepoRoot:    root,
		DiffText:    reviewDiff,
		DiffMap:     reviewDiffMap,
		Skills:      []Skill{testSkill("security", model.CategorySecurity)},
		Concurrency: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Tasks != 1 || res.Completed != 1 {
		t.Fatalf("tasks=%d completed=%d failed=%d", res.Tasks, res.Completed, res.Failed)
	}
	// ghost dropped; far line → file-level; two real findings remain
	var paths []string
	for _, f := range res.Findings {
		paths = append(paths, f.Path)
		if f.Path == "ghost.go" {
			t.Error("ghost.go should be dropped")
		}
	}
	if len(res.Findings) != 3 {
		t.Fatalf("findings = %d, want 3: %+v", len(res.Findings), res.Findings)
	}
	if res.Anchor.Dropped != 1 || res.Anchor.FileLevel != 1 {
		t.Errorf("anchor stats = %+v", res.Anchor)
	}
	// provenance + fingerprint assigned by Dedupe
	for _, f := range res.Findings {
		if f.Fingerprint == "" {
			t.Error("finding missing fingerprint")
		}
		if f.Scanners[0] != "ai-review" {
			t.Errorf("scanner = %v", f.Scanners)
		}
	}
	_ = paths
}

func TestReviewBudgetPartial(t *testing.T) {
	client, _ := staticLLM(t, `{"findings":[]}`, func(s *ai.Settings) {
		s.MaxCalls = 1 // one call total
	})
	res, err := Review(context.Background(), Options{
		Client:      client,
		RepoRoot:    t.TempDir(),
		DiffText:    reviewDiff,
		DiffMap:     reviewDiffMap,
		Skills:      []Skill{testSkill("security", model.CategorySecurity), testSkill("performance", model.CategoryPerformance), testSkill("correctness", model.CategoryQuality)},
		Concurrency: 1, // deterministic: sequential task execution
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.BudgetExhausted {
		t.Error("expected BudgetExhausted")
	}
	if res.Completed != 1 || res.Failed != 1 || res.Skipped != 1 {
		t.Fatalf("completed=%d failed=%d skipped=%d (want 1/1/1)", res.Completed, res.Failed, res.Skipped)
	}
	// partial results are still returned, not an error
	if res.Findings == nil {
		t.Error("Findings should be non-nil partial result")
	}
}

func TestReviewEmptyDiff(t *testing.T) {
	client, _ := staticLLM(t, `{"findings":[]}`, nil)
	res, err := Review(context.Background(), Options{
		Client:   client,
		RepoRoot: t.TempDir(),
		DiffText: "",
		DiffMap:  diff.Map{},
		Skills:   []Skill{testSkill("security", model.CategorySecurity)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Tasks != 0 || len(res.Findings) != 0 {
		t.Fatalf("empty diff should be a no-op: %+v", res)
	}
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
