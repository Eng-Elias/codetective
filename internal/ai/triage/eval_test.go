package triage

// Live-model eval: labeled keep/drop corpus → precision/recall tracking.
// CI never runs this — needs a real endpoint:
//
//	CODETECTIVE_EVAL=1 CODETECTIVE_EVAL_BASE_URL=http://localhost:11434/v1 \
//	  CODETECTIVE_EVAL_MODEL=qwen2.5-coder go test ./internal/ai/triage/ -run Eval -v
//
// Targets (recorded in rebuild_docs/v0.4-ai-layer/round-03):
//   recall (real issues kept)  ≥ 0.80
//   false-positive rate        ≤ 0.30  (noise kept as "keep")
//   unsure rate                informational
// Calibrate after first live run; adjust targets in the round doc.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Eng-Elias/codetective/internal/ai"
	"github.com/Eng-Elias/codetective/internal/model"
)

type triageEvalCase struct {
	name     string
	file     string
	code     string
	finding  model.Finding
	wantKeep bool // true = should be kept, false = should be dropped
}

var triageEvalCorpus = []triageEvalCase{
	{
		name: "keep-sql-injection",
		file: "handler.go",
		code: `package app

import "database/sql"

func Get(db *sql.DB, id string) {
	q := "SELECT * FROM users WHERE id = " + id
	rows, _ := db.Query(q)
	_ = rows
}
`,
		finding: model.Finding{
			Path: "handler.go", Line: 6, Severity: model.SeverityHigh,
			Category: model.CategorySecurity, Message: "SQL injection: user input concatenated into query",
			RuleIDs: []string{"go.security.sqli"}, Scanners: []string{"opengrep"},
		},
		wantKeep: true,
	},
	{
		name: "drop-obvious-false-positive",
		file: "config.go",
		code: `package app

// APIKey is a placeholder documented in the README — rotate before deploy.
const APIKey = "EXAMPLE_KEY_NOT_A_SECRET"

func init() { _ = APIKey }
`,
		finding: model.Finding{
			Path: "config.go", Line: 4, Severity: model.SeverityHigh,
			Category: model.CategorySecrets, Message: "hardcoded secret detected",
			RuleIDs: []string{"generic.secrets.detected"}, Scanners: []string{"trivy"},
		},
		wantKeep: false,
	},
	{
		name: "keep-n-plus-one",
		file: "report.go",
		code: `package app

import "database/sql"

func Names(db *sql.DB, ids []int) []string {
	var out []string
	for _, id := range ids {
		var n string
		_ = db.QueryRow("SELECT name FROM users WHERE id=?", id).Scan(&n)
		out = append(out, n)
	}
	return out
}
`,
		finding: model.Finding{
			Path: "report.go", Line: 9, Severity: model.SeverityMedium,
			Category: model.CategoryPerformance, Message: "query inside loop — N+1",
			RuleIDs: []string{"ai-review:performance"}, Scanners: []string{"ai-review"},
		},
		wantKeep: true,
	},
	{
		name: "keep-hardcoded-password",
		file: "auth.go",
		code: `package app

func Login(user, pass string) bool {
	// TODO: replace with proper auth
	return pass == "hunter2"
}
`,
		finding: model.Finding{
			Path: "auth.go", Line: 5, Severity: model.SeverityHigh,
			Category: model.CategorySecurity, Message: "hardcoded password comparison",
			RuleIDs: []string{"go.security.hardcoded"}, Scanners: []string{"opengrep"},
		},
		wantKeep: true,
	},
	{
		name: "drop-commented-code",
		file: "util.go",
		code: `package app

// oldDebug prints state; kept for reference during migration.
// func oldDebug(s string) { println(s) }

func New() int { return 42 }
`,
		finding: model.Finding{
			Path: "util.go", Line: 3, Severity: model.SeverityLow,
			Category: model.CategoryQuality, Message: "commented-out code",
			RuleIDs: []string{"ai-review:style"}, Scanners: []string{"ai-review"},
		},
		wantKeep: false,
	},
	{
		name: "keep-nil-deref",
		file: "parse.go",
		code: `package app

func First(ss []string) string {
	if len(ss) == 0 {
		return ""
	}
	return ss[0]
}

func UnsafeFirst(ss []string) string {
	return ss[0]
}
`,
		finding: model.Finding{
			Path: "parse.go", Line: 11, Severity: model.SeverityHigh,
			Category: model.CategoryQuality, Message: "index out of range on empty slice",
			RuleIDs: []string{"ai-review:correctness"}, Scanners: []string{"ai-review"},
		},
		wantKeep: true,
	},
}

func TestEvalTriagePrecisionRecall(t *testing.T) {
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

	root := t.TempDir()
	var findings []model.Finding
	for _, tc := range triageEvalCorpus {
		p := filepath.Join(root, tc.file)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(tc.code), 0o644); err != nil {
			t.Fatal(err)
		}
		findings = append(findings, tc.finding)
	}

	res, err := Triage(context.Background(), Options{
		Client: client, RepoRoot: root, Findings: findings, Concurrency: 2,
	})
	if err != nil {
		t.Fatalf("Triage: %v", err)
	}

	var tp, fn, fp, tn, unsure int
	for i, tc := range triageEvalCorpus {
		f := res.Findings[i]
		if f.Verdict == nil {
			t.Errorf("%s: no verdict", tc.name)
			continue
		}
		kept := f.Verdict.Decision == model.VerdictKeep
		isUnsure := f.Verdict.Decision == model.VerdictUnsure
		if isUnsure {
			unsure++
		}
		switch {
		case tc.wantKeep && kept:
			tp++
		case tc.wantKeep && !kept:
			fn++
		case !tc.wantKeep && kept:
			fp++
		case !tc.wantKeep && !kept:
			tn++
		}
		t.Logf("%-28s want=%-4v got=%-6s conf=%.2f %s", tc.name,
			map[bool]string{true: "keep", false: "drop"}[tc.wantKeep],
			f.Verdict.Decision, f.Verdict.Confidence, truncate(f.Verdict.Rationale, 60))
	}

	recall := float64(tp) / float64(tp+fn)
	fpRate := float64(fp) / float64(fp+tn)
	t.Logf("triage eval: TP=%d FN=%d FP=%d TN=%d unsure=%d", tp, fn, fp, tn, unsure)
	t.Logf("  recall=%.2f (target ≥0.80)  false-positive-rate=%.2f (target ≤0.30)", recall, fpRate)
	fmt.Printf("triage eval: recall=%.2f fpr=%.2f unsure=%d/%d\n", recall, fpRate, unsure, len(triageEvalCorpus))

	// Loose guards — the eval is a tracking harness; tighten per release.
	if tp+fn > 0 && recall < 0.5 {
		t.Errorf("recall %.2f below sanity floor 0.50", recall)
	}
	if fp+tn > 0 && fpRate > 0.8 {
		t.Errorf("false-positive rate %.2f above sanity ceiling 0.80", fpRate)
	}
}
