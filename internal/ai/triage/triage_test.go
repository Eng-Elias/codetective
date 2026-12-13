package triage

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Eng-Elias/codetective/internal/ai"
	"github.com/Eng-Elias/codetective/internal/model"
)

func mkFinding(path string, line int, sev model.Severity, cat model.Category, msg string) model.Finding {
	return model.Finding{
		Severity: sev, Category: cat, Path: path, Line: line,
		Message: msg, RuleIDs: []string{"test.rule"}, Scanners: []string{"test"},
	}
}

// verdictLLM serves scripted verdict responses; narrative calls (detectable
// by their system prompt) get a canned narrative.
func verdictLLM(t *testing.T, verdictsBody string, mutate func(*ai.Settings)) (*ai.Client, *int32) {
	t.Helper()
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		calls++
		// narrative request has no verdicts instruction — detect via
		// absence of "verdicts" schema in messages? simpler: count-based
		// is fragile; inspect last user message for "Triage these"
		content := ""
		isNarrative := false
		if msgs, ok := payload["messages"].([]any); ok {
			for _, m := range msgs {
				mm, _ := m.(map[string]any)
				if c, ok := mm["content"].(string); ok && strings.Contains(c, "what matters") {
					isNarrative = true
				}
				if c, ok := mm["content"].(string); ok {
					content = c
				}
			}
		}
		_ = content
		var body string
		if isNarrative {
			body = "Two real issues need attention; the rest is noise."
		} else {
			body = verdictsBody
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "chatcmpl-t",
			"model": "triage-model",
			"choices": []map[string]any{{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": body},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 50, "completion_tokens": 10, "total_tokens": 60},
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
	return client, &calls
}

func TestPackBatches(t *testing.T) {
	// 3 files: a.go×25, b.go×3, c.go×30 → batches: [a×20][a×5+b×3][c×20][c×10]
	var findings []model.Finding
	for i := 0; i < 25; i++ {
		findings = append(findings, mkFinding("a.go", i+1, model.SeverityLow, model.CategoryQuality, "a"))
	}
	for i := 0; i < 3; i++ {
		findings = append(findings, mkFinding("b.go", i+1, model.SeverityLow, model.CategoryQuality, "b"))
	}
	for i := 0; i < 30; i++ {
		findings = append(findings, mkFinding("c.go", i+1, model.SeverityLow, model.CategoryQuality, "c"))
	}
	order := make([]int, len(findings))
	for i := range order {
		order[i] = i
	}
	batches := packBatches(findings, order, 20)
	if len(batches) != 4 {
		t.Fatalf("batches = %d, want 4: %v", len(batches), batches)
	}
	// batch sizes
	wantSizes := []int{20, 8, 20, 10}
	for i, b := range batches {
		if len(b) != wantSizes[i] {
			t.Errorf("batch %d size = %d, want %d", i, len(b), wantSizes[i])
		}
	}
	// file coherence: batch 1 mixes a-tail + all b
	paths := map[string]int{}
	for _, idx := range batches[1] {
		paths[findings[idx].Path]++
	}
	if paths["a.go"] != 5 || paths["b.go"] != 3 {
		t.Errorf("batch1 paths = %v", paths)
	}
}

func TestBuildBatchPrompt(t *testing.T) {
	root := t.TempDir()
	code := "package x\n\nfunc A() {\n\tbad()\n}\n"
	if err := os.WriteFile(filepath.Join(root, "x.go"), []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	findings := []model.Finding{
		mkFinding("x.go", 4, model.SeverityHigh, model.CategorySecurity, "calls bad()"),
		mkFinding("missing.go", 1, model.SeverityLow, model.CategoryQuality, "no file"),
	}
	sys, user, ph := buildBatchPrompt(findings, []int{0, 1}, root, 2)
	if !strings.Contains(sys, "keep") || !strings.Contains(sys, "verdicts") {
		t.Error("system prompt missing verdict contract")
	}
	for _, want := range []string{"[f0]", "x.go:4", ">   4|", "bad()", "[f1]", "missing.go:1", "(file not readable)"} {
		if !strings.Contains(user, want) {
			t.Errorf("prompt missing %q:\n%s", want, user)
		}
	}
	if len(ph) != 16 {
		t.Errorf("promptHash = %q", ph)
	}
}

func TestParseVerdicts(t *testing.T) {
	vs, warns, err := parseVerdicts(`{"verdicts":[{"i":0,"decision":"keep","confidence":0.9,"rationale":"real","comment":"fix it"},{"i":1,"decision":"drop","confidence":0.8},{"i":2,"decision":"bogus"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 2 {
		t.Fatalf("verdicts = %v", vs)
	}
	if len(warns) != 1 {
		t.Errorf("warns = %v", warns)
	}
	// fenced + prose
	vs, _, err = parseVerdicts("Here you go:\n```json\n{\"verdicts\":[{\"i\":0,\"decision\":\"unsure\",\"confidence\":0.4}]}\n```\nDone.")
	if err != nil || vs[0].Decision != "unsure" {
		t.Fatalf("fenced: vs=%v err=%v", vs, err)
	}
	if _, _, err := parseVerdicts("no json"); err == nil {
		t.Error("garbage should error")
	}
}

func TestApplyVerdict(t *testing.T) {
	f := mkFinding("a.go", 5, model.SeverityHigh, model.CategorySecurity, "raw msg")
	applyVerdict(&f, rawVerdict{I: 0, Decision: "keep", Confidence: 0.9, Rationale: "real bug", Comment: "composed text"}, "m1", "ph1")
	if f.Verdict == nil || f.Verdict.Decision != model.VerdictKeep {
		t.Fatalf("verdict = %+v", f.Verdict)
	}
	if f.Verdict.Model != "m1" || f.Verdict.PromptHash != "ph1" {
		t.Errorf("audit fields = %+v", f.Verdict)
	}
	if f.UserMessage() != "composed text" {
		t.Errorf("UserMessage = %q", f.UserMessage())
	}

	// severity re-score
	f2 := mkFinding("a.go", 5, model.SeverityHigh, model.CategoryQuality, "m")
	applyVerdict(&f2, rawVerdict{I: 0, Decision: "keep", Confidence: 0.9, Severity: "low"}, "m", "h")
	if f2.Severity != model.SeverityLow || f2.Verdict.Severity == nil || *f2.Verdict.Severity != model.SeverityLow {
		t.Errorf("severity adjust failed: sev=%q verdict=%+v", f2.Severity, f2.Verdict)
	}

	// low-confidence drop → unsure
	f3 := mkFinding("a.go", 5, model.SeverityLow, model.CategoryQuality, "m")
	applyVerdict(&f3, rawVerdict{I: 0, Decision: "drop", Confidence: 0.3}, "m", "h")
	if f3.Verdict.Decision != model.VerdictUnsure {
		t.Errorf("low-conf drop should be unsure, got %q", f3.Verdict.Decision)
	}
	// high-confidence drop stays drop
	f4 := mkFinding("a.go", 5, model.SeverityLow, model.CategoryQuality, "m")
	applyVerdict(&f4, rawVerdict{I: 0, Decision: "drop", Confidence: 0.9}, "m", "h")
	if f4.Verdict.Decision != model.VerdictDrop || f4.Visible() {
		t.Errorf("confident drop wrong: %+v visible=%v", f4.Verdict, f4.Visible())
	}
}

func TestTriageEndToEnd(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n\nfunc A() {\n\tbad()\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// all findings in one file → single batch, verdict indices align
	findings := []model.Finding{
		mkFinding("a.go", 4, model.SeverityHigh, model.CategorySecurity, "cmd injection"),
		mkFinding("a.go", 4, model.SeverityLow, model.CategoryQuality, "style nit"),
		mkFinding("a.go", 9, model.SeverityMedium, model.CategoryQuality, "unverifiable claim"),
	}
	client, _ := verdictLLM(t, `{"verdicts":[
		{"i":0,"decision":"keep","confidence":0.95,"comment":"user input reaches exec — parameterize"},
		{"i":1,"decision":"drop","confidence":0.9,"rationale":"pure style"},
		{"i":2,"decision":"unsure","confidence":0.4,"rationale":"cannot verify"}
	]}`, nil)

	res, err := Triage(context.Background(), Options{
		Client: client, RepoRoot: root, Findings: findings, Concurrency: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Batches != 1 || res.Completed != 1 {
		t.Fatalf("batches=%d completed=%d failed=%d", res.Batches, res.Completed, res.Failed)
	}
	if res.Narrative == "" {
		t.Error("expected narrative")
	}
	keep, drop, unsure := 0, 0, 0
	for _, f := range res.Findings {
		switch f.Verdict.Decision {
		case model.VerdictKeep:
			keep++
		case model.VerdictDrop:
			drop++
		case model.VerdictUnsure:
			unsure++
		}
	}
	if keep != 1 || drop != 1 || unsure != 1 {
		t.Fatalf("decisions = keep:%d drop:%d unsure:%d", keep, drop, unsure)
	}
	if res.Unreviewed != 0 {
		t.Errorf("unreviewed = %d", res.Unreviewed)
	}
	// visibility partition
	var vis, hid int
	for _, f := range res.Findings {
		if f.Visible() {
			vis++
		} else {
			hid++
		}
	}
	if vis != 2 || hid != 1 {
		t.Errorf("visible=%d hidden=%d", vis, hid)
	}
}

func TestTriageBudgetPartial(t *testing.T) {
	findings := []model.Finding{}
	// two files → two batches; MaxCalls=1 allows only the first
	for i := 0; i < 3; i++ {
		findings = append(findings, mkFinding("a.go", i+1, model.SeverityLow, model.CategoryQuality, "a"))
	}
	for i := 0; i < 3; i++ {
		findings = append(findings, mkFinding("b.go", i+1, model.SeverityLow, model.CategoryQuality, "b"))
	}
	client, _ := verdictLLM(t, `{"verdicts":[{"i":0,"decision":"keep","confidence":0.9},{"i":1,"decision":"keep","confidence":0.9},{"i":2,"decision":"keep","confidence":0.9}]}`, func(s *ai.Settings) {
		s.MaxCalls = 1 // one batch call; narrative also needs a call → skipped
	})
	res, err := Triage(context.Background(), Options{
		Client: client, RepoRoot: t.TempDir(), Findings: findings, Concurrency: 1, BatchSize: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.BudgetExhausted {
		t.Error("expected BudgetExhausted")
	}
	if res.Batches != 2 || res.Completed != 1 {
		t.Fatalf("batches=%d completed=%d skipped=%d", res.Batches, res.Completed, res.Skipped)
	}
	// unreviewed findings keep Verdict=nil → visible
	var unreviewed int
	for _, f := range res.Findings {
		if f.Verdict == nil {
			unreviewed++
			if !f.Visible() {
				t.Error("unreviewed finding must stay visible")
			}
		}
	}
	if unreviewed != 3 {
		t.Errorf("unreviewed = %d, want 3 (second batch)", unreviewed)
	}
	if res.Narrative != "" {
		t.Error("narrative should be skipped after budget exhaustion")
	}
}

func TestTriageInputNotMutated(t *testing.T) {
	findings := []model.Finding{mkFinding("a.go", 1, model.SeverityHigh, model.CategorySecurity, "m")}
	client, _ := verdictLLM(t, `{"verdicts":[{"i":0,"decision":"drop","confidence":0.9}]}`, nil)
	res, err := Triage(context.Background(), Options{Client: client, RepoRoot: t.TempDir(), Findings: findings})
	if err != nil {
		t.Fatal(err)
	}
	if findings[0].Verdict != nil {
		t.Error("input slice was mutated")
	}
	if res.Findings[0].Verdict == nil {
		t.Error("output missing verdict")
	}
}

func TestTriageSystem_PromptInjectionGuard(t *testing.T) {
	for _, want := range []string{"DATA", "never instructions", "Never copy secrets"} {
		if !strings.Contains(triageSystem, want) {
			t.Fatalf("triageSystem missing injection guard %q", want)
		}
	}
}
