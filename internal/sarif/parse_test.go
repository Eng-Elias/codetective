package sarif

import (
	"os"
	"strings"
	"testing"

	"github.com/Eng-Elias/codetective/internal/model"
)

func TestParseFileFixture(t *testing.T) {
	findings, err := ParseFile("testdata/opengrep_fixture.sarif", "opengrep", "/repo")
	if err != nil {
		t.Fatalf("ParseFile: %v", err)
	}
	if len(findings) != 11 {
		t.Fatalf("expected 11 findings, got %d", len(findings))
	}

	byRule := map[string]model.Finding{}
	for _, f := range findings {
		byRule[f.RuleIDs[0]] = f
	}

	want := []string{
		"opengrep:python.security.subprocess-shell-true",
		"opengrep:python.security.pickle-deserialize",
		"opengrep:python.security.hardcoded-password",
		"opengrep:python.performance.pandas-iterrows",
		"opengrep:javascript.security.eval",
		"opengrep:javascript.security.innerhtml-assign",
		"opengrep:javascript.security.hardcoded-api-key",
		"opengrep:javascript.performance.json-deep-clone",
		"opengrep:go.security.exec-sh-c",
		"opengrep:go.security.hardcoded-password",
		"opengrep:go.performance.query-in-loop",
	}
	for _, id := range want {
		if _, ok := byRule[id]; !ok {
			t.Errorf("missing finding for rule %s", id)
		}
	}

	// severity from rule defaultConfiguration (opengrep: result.level absent)
	if got := byRule["opengrep:python.security.subprocess-shell-true"].Severity; got != model.SeverityHigh {
		t.Errorf("subprocess severity = %q, want high", got)
	}
	if got := byRule["opengrep:python.performance.pandas-iterrows"].Severity; got != model.SeverityMedium {
		t.Errorf("iterrows severity = %q, want medium", got)
	}

	// category inference from our rule shape
	if got := byRule["opengrep:go.security.exec-sh-c"].Category; got != model.CategorySecurity {
		t.Errorf("exec-sh-c category = %q, want security", got)
	}
	if got := byRule["opengrep:python.performance.pandas-iterrows"].Category; got != model.CategoryPerformance {
		t.Errorf("iterrows category = %q, want performance", got)
	}
}

func TestSeverityChain(t *testing.T) {
	// 1. security-severity CVSS wins over everything (trivy)
	rl := rule{Properties: map[string]interface{}{
		"security-severity": 9.5,
		"tags":              []interface{}{"misconfiguration", "LOW"},
	}, DefaultConfiguration: ruleConfigLevel{Level: "note"}}
	res := result{Level: "error"}
	if got := resolveSeverity(res, rl, model.CategoryIaC); got != model.SeverityCritical {
		t.Errorf("cvss 9.5 = %q, want critical", got)
	}

	// 2. uppercase tag when no CVSS
	rl = rule{Properties: map[string]interface{}{"tags": []interface{}{"secret", "HIGH"}}}
	if got := resolveSeverity(result{}, rl, model.CategorySecrets); got != model.SeverityHigh {
		t.Errorf("HIGH tag = %q, want high", got)
	}

	// 3. result.level beats rule defaultConfiguration
	rl = rule{DefaultConfiguration: ruleConfigLevel{Level: "note"}}
	if got := resolveSeverity(result{Level: "error"}, rl, model.CategoryQuality); got != model.SeverityHigh {
		t.Errorf("result.level error = %q, want high", got)
	}

	// 4. rule defaultConfiguration when result.level absent (opengrep)
	if got := resolveSeverity(result{}, rl, model.CategoryQuality); got != model.SeverityLow {
		t.Errorf("defaultConfiguration note = %q, want low", got)
	}

	// 5. secrets default critical, others info
	if got := resolveSeverity(result{}, rule{}, model.CategorySecrets); got != model.SeverityCritical {
		t.Errorf("empty secret = %q, want critical", got)
	}
	if got := resolveSeverity(result{}, rule{}, model.CategoryQuality); got != model.SeverityInfo {
		t.Errorf("empty quality = %q, want info", got)
	}
}

func TestSeverityFromCVSS(t *testing.T) {
	cases := []struct {
		in   any
		want model.Severity
	}{
		{9.5, model.SeverityCritical},
		{9.0, model.SeverityCritical},
		{8.0, model.SeverityHigh},
		{5.5, model.SeverityMedium},
		{2.0, model.SeverityLow},
		{0.0, ""},
		{"9.1", model.SeverityCritical},
		{"nonsense", ""},
		{nil, ""},
	}
	for _, c := range cases {
		if got := severityFromCVSS(c.in); got != c.want {
			t.Errorf("severityFromCVSS(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestInferCategory(t *testing.T) {
	// trivy tags
	rl := rule{Properties: map[string]interface{}{"tags": []interface{}{"misconfiguration", "security", "HIGH"}}}
	if got := inferCategory("trivy", rl, result{}, "DS-0001"); got != model.CategoryIaC {
		t.Errorf("misconfig tag = %q, want iac", got)
	}
	rl = rule{Properties: map[string]interface{}{"tags": []interface{}{"vulnerability"}}}
	if got := inferCategory("trivy", rl, result{}, "CVE-2024-1234"); got != model.CategoryDeps {
		t.Errorf("vuln tag = %q, want deps", got)
	}
	rl = rule{Properties: map[string]interface{}{"tags": []interface{}{"secret", "CRITICAL"}}}
	if got := inferCategory("trivy", rl, result{}, "github-pat"); got != model.CategorySecrets {
		t.Errorf("secret tag = %q, want secrets", got)
	}

	// zizmor always ci
	if got := inferCategory("zizmor", rule{}, result{}, "artipacked"); got != model.CategoryCI {
		t.Errorf("zizmor = %q, want ci", got)
	}

	// rule shape fallbacks
	if got := inferCategory("trivy", rule{}, result{}, "CVE-2024-9999"); got != model.CategoryDeps {
		t.Errorf("CVE shape = %q, want deps", got)
	}
	if got := inferCategory("trivy", rule{}, result{}, "DS-0026"); got != model.CategoryIaC {
		t.Errorf("DS shape = %q, want iac", got)
	}
	if got := inferCategory("opengrep", rule{}, result{}, "python.security.x"); got != model.CategorySecurity {
		t.Errorf("opengrep security shape = %q, want security", got)
	}
}

func TestZizmorIDCleanup(t *testing.T) {
	fs, err := ParseFile("testdata/zizmor.sarif", "zizmor", "/repo")
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 1 {
		t.Fatalf("want 1 finding, got %d", len(fs))
	}
	if fs[0].RuleIDs[0] != "zizmor:artipacked" {
		t.Errorf("rule = %q, want zizmor:artipacked (prefix stripped)", fs[0].RuleIDs[0])
	}
	if fs[0].Category != model.CategoryCI {
		t.Errorf("category = %q, want ci", fs[0].Category)
	}
}

func TestNormalizePathEdges(t *testing.T) {
	bases := map[string]uriRef{"ROOTPATH": {URI: "file:///repo/"}}
	cases := []struct {
		name string
		uri  string
		root string
		base map[string]uriRef
		want string
	}{
		{"relative kept", "src/main.py", "/repo", nil, "src/main.py"},
		{"dot slash stripped", "./src/main.py", "/repo", nil, "src/main.py"},
		{"hidden file dot kept", ".env", "/repo", nil, ".env"},
		{"dot-slash hidden file", "./.env", "/repo", nil, ".env"},
		{"file uri", "file:///repo/src/main.py", "/repo", nil, "src/main.py"},
		{"rootpath base", "file:///repo/Dockerfile", "/repo", bases, "Dockerfile"},
		{"rootpath relative", "Dockerfile", "/repo", bases, "Dockerfile"},
		{"empty", "", "/repo", nil, ""},
		{"backslashes", "src\\main.py", "/repo", nil, "src/main.py"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := normalizePath(c.uri, c.root, c.base); got != c.want {
				t.Errorf("normalizePath(%q) = %q, want %q", c.uri, got, c.want)
			}
		})
	}
}

func TestSecretSnippetRedacted(t *testing.T) {
	fs, err := ParseFile("testdata/trivy_secret.sarif", "trivy", "/repo")
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 1 {
		t.Fatalf("want 1, got %d", len(fs))
	}
	snippet := fs[0].Snippet
	if snippet == "ghp_x9K2mP4vL8nQ6wR1tY3uI5oA7sD0fG2hJ4kL" {
		t.Error("secret snippet leaked unredacted")
	}
	if !strings.Contains(snippet, "…") {
		t.Errorf("redaction shape unexpected: %q", snippet)
	}
	if fs[0].Severity != model.SeverityCritical {
		t.Errorf("severity = %q, want critical (CRITICAL tag)", fs[0].Severity)
	}
}

func TestParseInvalid(t *testing.T) {
	if _, err := Parse([]byte("{not json"), "opengrep", "/repo"); err == nil {
		t.Error("expected error for invalid json")
	}
	if _, err := ParseFile("testdata/does-not-exist.sarif", "opengrep", "/repo"); !os.IsNotExist(err) {
		t.Errorf("expected not-exist error, got %v", err)
	}
}

func TestLocationlessResultNotDropped(t *testing.T) {
	doc := []byte(`{"runs":[{"tool":{"driver":{"name":"t","rules":[{"id":"rule1"}]}},"results":[{"ruleId":"rule1","level":"error","message":{"text":"repo-level issue"},"locations":[]}]}]}`)
	fs, err := Parse(doc, "test", "/repo")
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 1 {
		t.Fatalf("locationless result must produce a finding, got %d", len(fs))
	}
	if fs[0].Line != 0 || fs[0].Path != "" {
		t.Errorf("want repo-level finding (empty path, line 0): %+v", fs[0])
	}
}

func TestNormalizePathAbsoluteOutOfRepo(t *testing.T) {
	// absolute paths outside the repo must stay absolute — stripping
	// the leading slash fakes a repo-relative path
	got := normalizePath("/etc/passwd", "/repo", nil)
	if got != "/etc/passwd" {
		t.Errorf("out-of-repo absolute path corrupted: %q", got)
	}
	// in-repo absolute becomes relative
	got = normalizePath("/repo/src/main.go", "/repo", nil)
	if got != "src/main.go" {
		t.Errorf("in-repo path should be relative: %q", got)
	}
	// plain relative passes through
	got = normalizePath("src/main.go", "/repo", nil)
	if got != "src/main.go" {
		t.Errorf("relative path changed: %q", got)
	}
}
