package sarif

import (
	"os"
	"testing"

	"github.com/Eng-Elias/codetective/internal/model"
)

func TestParseFileFixture(t *testing.T) {
	repoRoot := "/repo"
	findings, err := ParseFile("testdata/opengrep_fixture.sarif", "opengrep", repoRoot)
	if err != nil {
		t.Fatalf("ParseFile: %v", err)
	}
	if len(findings) != 11 {
		t.Fatalf("expected 11 findings, got %d", len(findings))
	}

	byRule := map[string]model.Finding{}
	for _, f := range findings {
		byRule[f.RuleID] = f
	}

	// rule IDs normalized: no path junk, no duplicated segments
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

	// severity comes from rule defaultConfiguration, not result level
	if got := byRule["opengrep:python.security.subprocess-shell-true"].Severity; got != model.SeverityHigh {
		t.Errorf("subprocess severity = %q, want high", got)
	}
	if got := byRule["opengrep:python.performance.pandas-iterrows"].Severity; got != model.SeverityMedium {
		t.Errorf("iterrows severity = %q, want medium", got)
	}

	// category inference
	if got := byRule["opengrep:go.security.exec-sh-c"].Category; got != model.CategorySecurity {
		t.Errorf("exec-sh-c category = %q, want security", got)
	}

	// scanner provenance
	for _, f := range findings {
		if len(f.Scanners) != 1 || f.Scanners[0] != "opengrep" {
			t.Errorf("finding %s scanners = %v, want [opengrep]", f.RuleID, f.Scanners)
		}
	}
}

func TestNormalizePath(t *testing.T) {
	cases := []struct {
		uri, root, want string
	}{
		{"src/main.py", "/repo", "src/main.py"},
		{"./src/main.py", "/repo", "src/main.py"},
		{"file:///repo/src/main.py", "/repo", "src/main.py"},
		{"/repo/src/main.py", "/repo", "src/main.py"},
		{"e2e/fixtures/vulnapp/app.js", "/repo", "e2e/fixtures/vulnapp/app.js"},
		{"", "/repo", ""},
	}
	for _, c := range cases {
		if got := normalizePath(c.uri, c.root); got != c.want {
			t.Errorf("normalizePath(%q, %q) = %q, want %q", c.uri, c.root, got, c.want)
		}
	}
}

func TestCleanRuleID(t *testing.T) {
	cases := map[string]string{
		"rules.python.python.security.x":              "python.security.x",
		"rules.go.go.performance.query-in-loop":       "go.performance.query-in-loop",
		"media.somehost.deep.path.python.security.x":  "python.security.x",
		"python.security.direct":                      "python.security.direct",
		"unrelated.thing":                             "unrelated.thing",
	}
	for in, want := range cases {
		if got := cleanRuleID(in); got != want {
			t.Errorf("cleanRuleID(%q) = %q, want %q", in, got, want)
		}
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
