package report

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Eng-Elias/codetective/internal/baseline"
	"github.com/Eng-Elias/codetective/internal/model"
)

// Meta decorates the report header.
type Meta struct {
	Target string // e.g. branch or repo label
	Scope  string // "added" (diff-scoped) or "full"
	// Narrative is the AI triage "what matters" summary (v0.4); empty
	// when triage is off or unavailable.
	Narrative string
	// ShowDropped appends the triage-dropped findings section (the
	// --show-dropped audit view). Dropped findings are always in JSON.
	ShowDropped bool
	// RulesetVersion pins the bundled ruleset (rules/VERSION) for
	// reproducibility and support debugging; "" = unknown/unversioned.
	RulesetVersion string
	// Baseline, when non-nil, renders new/existing/fixed delta counts,
	// marks new findings, and lists resolved entries.
	Baseline *baseline.Delta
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
//
// With AI triage verdicts present, findings partition three ways:
// visible (keep + unreviewed) in category sections, unsure in a
// "possibly relevant" tier, and drop hidden unless meta.ShowDropped.
func Markdown(findings []model.Finding, meta Meta) string {
	var visible, unsure, dropped []model.Finding
	for _, f := range findings {
		switch {
		case f.Dropped():
			dropped = append(dropped, f)
		case f.Unsure():
			unsure = append(unsure, f)
		default:
			visible = append(visible, f)
		}
	}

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
	findingCount := len(visible) + len(unsure)
	header := fmt.Sprintf("**Target:** `%s` · **Scope:** %s · **Findings:** %d", target, scope, findingCount)
	if meta.RulesetVersion != "" && meta.RulesetVersion != "unknown" {
		header += fmt.Sprintf(" · ruleset `%s`", meta.RulesetVersion)
	}
	if len(dropped) > 0 {
		header += fmt.Sprintf(" · %d set aside by AI review", len(dropped))
	}
	// baseline delta over the rendered set: 🆕 new-to-baseline,
	// existing = seen before, fixed = resolved since last run
	if meta.Baseline != nil {
		newCount := 0
		for _, f := range append(append([]model.Finding{}, visible...), unsure...) {
			if meta.Baseline.IsNew(f.Fingerprint) {
				newCount++
			}
		}
		header += fmt.Sprintf(" · 🆕 %d new · %d existing · ✅ %d fixed",
			newCount, findingCount-newCount, len(meta.Baseline.Fixed))
	}
	b.WriteString(header + "\n\n")

	if meta.Narrative != "" {
		fmt.Fprintf(&b, "> **What matters:** %s\n\n", meta.Narrative)
	}

	// counts by category x severity — over visible + unsure only
	counts := map[model.Category]map[model.Severity]int{}
	byCat := map[model.Category][]model.Finding{}
	for _, f := range append(append([]model.Finding{}, visible...), unsure...) {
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

	if findingCount == 0 {
		if len(dropped) > 0 {
			fmt.Fprintf(&b, "✅ No actionable findings — %d candidate(s) reviewed and set aside.\n", len(dropped))
		} else {
			b.WriteString("✅ No findings.\n")
		}
	} else {
		// collapsible per-category sections (visible only)
		for _, c := range categoryOrder {
			var fs []model.Finding
			for _, f := range byCat[c.cat] {
				if !f.Unsure() {
					fs = append(fs, f)
				}
			}
			if len(fs) == 0 {
				continue
			}
			fmt.Fprintf(&b, "<details open>\n<summary><b>%s %s (%d)</b></summary>\n\n", c.icon, c.label, len(fs))
			for _, f := range fs {
				writeFinding(&b, f, meta.Baseline != nil && meta.Baseline.IsNew(f.Fingerprint))
			}
			b.WriteString("</details>\n\n")
		}

		// "possibly relevant" tier — low-confidence drops stay visible
		if len(unsure) > 0 {
			fmt.Fprintf(&b, "<details>\n<summary><b>🤔 Possibly relevant (%d)</b> — low-confidence, verify before acting</summary>\n\n", len(unsure))
			for _, f := range unsure {
				writeFinding(&b, f, meta.Baseline != nil && meta.Baseline.IsNew(f.Fingerprint))
				if f.Verdict != nil && f.Verdict.Rationale != "" {
					fmt.Fprintf(&b, "  <sub>triage: %s</sub>\n", f.Verdict.Rationale)
				}
			}
			b.WriteString("</details>\n\n")
		}
	}

	// audit view — dropped findings with rationale
	if meta.ShowDropped && len(dropped) > 0 {
		fmt.Fprintf(&b, "<details>\n<summary><b>🚫 Set aside by AI review (%d)</b></summary>\n\n", len(dropped))
		for _, f := range dropped {
			writeFinding(&b, f, false)
			if f.Verdict != nil {
				var meta []string
				if f.Verdict.Rationale != "" {
					meta = append(meta, "why: "+f.Verdict.Rationale)
				}
				meta = append(meta, fmt.Sprintf("confidence: %.0f%%", f.Verdict.Confidence*100))
				if f.Verdict.Model != "" {
					meta = append(meta, "model: "+f.Verdict.Model)
				}
				fmt.Fprintf(&b, "  <sub>%s</sub>\n", strings.Join(meta, " · "))
			}
		}
		b.WriteString("</details>\n")
	}

	// resolved findings — present in baseline, absent from this run
	if meta.Baseline != nil && len(meta.Baseline.Fixed) > 0 {
		fmt.Fprintf(&b, "<details>\n<summary><b>✅ Resolved since baseline (%d)</b></summary>\n\n", len(meta.Baseline.Fixed))
		for _, e := range meta.Baseline.Fixed {
			loc := e.Path
			if e.Line > 0 {
				loc = fmt.Sprintf("%s:%d", e.Path, e.Line)
			}
			msg := strings.TrimSpace(e.Message)
			if i := strings.IndexByte(msg, '\n'); i >= 0 {
				msg = msg[:i]
			}
			fmt.Fprintf(&b, "- ~~**%s** `%s` — %s~~\n", strings.ToUpper(string(e.Severity)), loc, msg)
		}
		b.WriteString("</details>\n")
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

func writeFinding(b *strings.Builder, f model.Finding, isNew bool) {
	loc := f.Path
	if f.Line > 0 {
		loc = fmt.Sprintf("%s:%d", f.Path, f.Line)
	}
	if loc == "" {
		loc = "(repository)"
	}
	// one-line summary for the bullet; multiline detail stays indented.
	// Triage-composed comments take precedence over raw scanner text.
	msg := strings.TrimSpace(f.UserMessage())
	firstLine := msg
	if i := strings.IndexByte(msg, '\n'); i >= 0 {
		firstLine = msg[:i]
	}
	if isNew {
		fmt.Fprintf(b, "- 🆕 **%s** `%s` — %s\n", strings.ToUpper(string(f.Severity)), loc, firstLine)
	} else {
		fmt.Fprintf(b, "- **%s** `%s` — %s\n", strings.ToUpper(string(f.Severity)), loc, firstLine)
	}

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
	if f.SuggestedFix != nil && strings.TrimSpace(f.SuggestedFix.Diff) != "" {
		meta = append(meta, "fix: suggested")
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
