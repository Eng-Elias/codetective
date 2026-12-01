package report

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Eng-Elias/codetective/internal/model"
)

// Meta decorates the report header.
type Meta struct {
	Target string // e.g. branch or repo label
	Scope  string // "added" (diff-scoped) or "full"
}

// category display order + labels, mirroring the research report style.
var categoryOrder = []struct {
	cat   model.Category
	label string
	icon  string
}{
	{model.CategorySecurity, "Security", "🔒"},
	{model.CategorySecrets, "Secrets", "🔑"},
	{model.CategoryDeps, "Dependencies", "📦"},
	{model.CategoryIaC, "IaC Misconfigurations", "☁️"},
	{model.CategoryCI, "CI/CD", "⚙️"},
	{model.CategoryPerformance, "Performance", "⚡"},
	{model.CategoryQuality, "Quality", "🧹"},
}

var severities = []model.Severity{
	model.SeverityCritical, model.SeverityHigh, model.SeverityMedium, model.SeverityLow,
}

// Markdown renders findings as the human report. Output is fully
// deterministic (findings arrive pre-sorted; sections iterate fixed
// category order) so snapshot tests and PR-comment diffs stay clean.
func Markdown(findings []model.Finding, meta Meta) string {
	var b strings.Builder
	b.WriteString("## 🔍 Scan Report\n\n")

	target := meta.Target
	if target == "" {
		target = "workspace"
	}
	scope := meta.Scope
	if scope == "" {
		scope = "full"
	}
	fmt.Fprintf(&b, "**Target:** `%s` · **Scope:** %s · **Findings:** %d\n\n", target, scope, len(findings))

	// counts by category x severity
	counts := map[model.Category]map[model.Severity]int{}
	byCat := map[model.Category][]model.Finding{}
	for _, f := range findings {
		if counts[f.Category] == nil {
			counts[f.Category] = map[model.Severity]int{}
		}
		counts[f.Category][f.Severity]++
		byCat[f.Category] = append(byCat[f.Category], f)
	}

	// summary table — only categories with findings
	b.WriteString("| Category | Critical | High | Medium | Low |\n")
	b.WriteString("|---|---|---|---|---|\n")
	for _, c := range categoryOrder {
		row, ok := counts[c.cat]
		if !ok {
			continue
		}
		fmt.Fprintf(&b, "| %s | %d | %d | %d | %d |\n", c.label,
			row[model.SeverityCritical], row[model.SeverityHigh],
			row[model.SeverityMedium], row[model.SeverityLow])
	}
	b.WriteString("\n")

	if len(findings) == 0 {
		b.WriteString("✅ No findings.\n")
		return b.String()
	}

	// collapsible per-category sections
	for _, c := range categoryOrder {
		fs, ok := byCat[c.cat]
		if !ok {
			continue
		}
		fmt.Fprintf(&b, "<details open>\n<summary><b>%s %s (%d)</b></summary>\n\n", c.icon, c.label, len(fs))
		for _, f := range fs {
			writeFinding(&b, f)
		}
		b.WriteString("</details>\n\n")
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

func writeFinding(b *strings.Builder, f model.Finding) {
	loc := f.Path
	if f.Line > 0 {
		loc = fmt.Sprintf("%s:%d", f.Path, f.Line)
	}
	if loc == "" {
		loc = "(repository)"
	}
	// one-line summary for the bullet; multiline detail stays indented
	msg := strings.TrimSpace(f.Message)
	firstLine := msg
	if i := strings.IndexByte(msg, '\n'); i >= 0 {
		firstLine = msg[:i]
	}
	fmt.Fprintf(b, "- **%s** `%s` — %s\n", strings.ToUpper(string(f.Severity)), loc, firstLine)

	// provenance line: rules, scanners, snippet
	var meta []string
	if len(f.RuleIDs) > 0 {
		rules := append([]string(nil), f.RuleIDs...)
		sort.Strings(rules)
		quoted := make([]string, len(rules))
		for i, r := range rules {
			quoted[i] = "`" + r + "`"
		}
		meta = append(meta, "rules: "+strings.Join(quoted, ", "))
	}
	if len(f.Scanners) > 0 {
		meta = append(meta, "tools: "+strings.Join(f.Scanners, ", "))
	}
	if snip := strings.TrimSpace(f.Snippet); snip != "" {
		snip = strings.ReplaceAll(snip, "\n", " ")
		if len(snip) > 120 {
			snip = snip[:117] + "..."
		}
		meta = append(meta, "snippet: `"+snip+"`")
	}
	if len(meta) > 0 {
		fmt.Fprintf(b, "  <sub>%s</sub>\n", strings.Join(meta, " · "))
	}
	// remaining message lines (trivy multi-line detail) as indented block
	if rest := strings.TrimSpace(strings.TrimPrefix(msg, firstLine)); rest != "" {
		for _, line := range strings.Split(rest, "\n") {
			fmt.Fprintf(b, "  %s\n", line)
		}
	}
}
