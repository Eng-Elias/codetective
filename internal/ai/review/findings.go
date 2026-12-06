package review

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Eng-Elias/codetective/internal/model"
	"github.com/Eng-Elias/codetective/internal/patch"
)

// outputContract is appended to every skill's system prompt — the shared
// response schema the agent must emit as its final message.
const outputContract = `

## Output contract

When your review is complete, reply with ONLY a JSON object — no prose,
no markdown fences — of the form:

{"findings": [{"path": "repo/relative/file.go", "line": 123,
  "severity": "critical|high|medium|low|info",
  "category": "security|deps|secrets|iac|ci|quality|performance",
  "message": "what is wrong and why it matters",
  "suggestion": "how to fix it (optional)",
  "fix": "unified diff fixing the issue (optional)"}]}

Rules:
- "path" is repo-relative, "/" separators, HEAD-side path.
- "line" is the NEW-file line number of the offending code — a line that
  appears in this diff (added/context line, right side).
- Omit "category" to use your persona's default; only override when the
  issue truly belongs to another category (e.g. a leaked secret found
  during a security pass → "secrets").
- An empty findings array {"findings": []} is a valid, expected outcome
  for clean code. Do not invent issues to look thorough.
- "suggestion" should be concrete (a code change or command), not vague.
- "fix" is a standard unified diff ("--- a/path", "+++ b/path",
  "@@ -a,b +c,d @@" hunks) against the CURRENT file — emit only when you
  can produce correct context lines; a wrong-context diff is worse than
  none. Omit when unsure.`

// rawFinding is the JSON shape the agent emits.
type rawFinding struct {
	Path       string `json:"path"`
	Line       int    `json:"line"`
	Severity   string `json:"severity"`
	Category   string `json:"category"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion"`
	Fix        string `json:"fix"`
}

var validCategories = map[string]bool{
	string(model.CategorySecurity):    true,
	string(model.CategoryDeps):        true,
	string(model.CategorySecrets):     true,
	string(model.CategoryIaC):         true,
	string(model.CategoryCI):          true,
	string(model.CategoryQuality):     true,
	string(model.CategoryPerformance): true,
}

// toFinding normalizes one raw finding: validates/enums severity and
// category, falls back to the skill's default category, stamps the
// ai-review provenance, and attaches the suggestion as snippet context.
func (r rawFinding) toFinding(skill Skill) (model.Finding, error) {
	path := strings.TrimSpace(strings.ReplaceAll(r.Path, "\\", "/"))
	path = strings.TrimPrefix(path, "./")
	if path == "" {
		return model.Finding{}, fmt.Errorf("finding missing path")
	}
	sev := model.Severity(strings.ToLower(strings.TrimSpace(r.Severity)))
	switch sev {
	case model.SeverityCritical, model.SeverityHigh, model.SeverityMedium,
		model.SeverityLow, model.SeverityInfo:
	default:
		sev = model.SeverityMedium
	}
	cat := model.Category(strings.ToLower(strings.TrimSpace(r.Category)))
	if !validCategories[string(cat)] {
		cat = skill.Category
	}
	msg := strings.TrimSpace(r.Message)
	if msg == "" {
		return model.Finding{}, fmt.Errorf("finding on %s:%d has empty message", path, r.Line)
	}
	f := model.Finding{
		Severity: sev,
		Category: cat,
		Path:     path,
		Line:     r.Line,
		Message:  msg,
		RuleIDs:  []string{"ai-review:" + skill.ID},
		Scanners: []string{"ai-review"},
	}
	sugg := strings.TrimSpace(r.Suggestion)
	if sugg != "" {
		f.Snippet = sugg
	}
	if fx := strings.TrimSpace(r.Fix); fx != "" && patch.ContainsPath(fx, f.Path) {
		f.SuggestedFix = &model.Fix{Diff: fx, Summary: sugg}
	}
	return f, nil
}

// parseFindings extracts the findings array from the agent's final
// message. Tolerates markdown fences and surrounding prose — models
// frequently wrap JSON despite instructions.
func parseFindings(content string) ([]rawFinding, error) {
	s := strings.TrimSpace(content)
	// Strip a leading/trailing ``` fence if present.
	if strings.HasPrefix(s, "```") {
		if i := strings.Index(s, "\n"); i >= 0 {
			s = s[i+1:]
		}
		if j := strings.LastIndex(s, "```"); j >= 0 {
			s = s[:j]
		}
		s = strings.TrimSpace(s)
	}
	// Try the whole string as {"findings": [...]} or [...].
	if fs, ok := decodeFindings(s); ok {
		return fs, nil
	}
	// Otherwise scan for the first balanced JSON array or object.
	for i := 0; i < len(s); i++ {
		if s[i] != '[' && s[i] != '{' {
			continue
		}
		if fs, ok := decodeFindings(s[i:]); ok {
			return fs, nil
		}
		// decodeFindings on a prefix needs the full remainder; try
		// progressively — cheaper: find matching close via decoder.
		if fs, ok := decodePrefix(s[i:]); ok {
			return fs, nil
		}
	}
	return nil, fmt.Errorf("no findings JSON found in agent output (%d chars)", len(content))
}

// decodeFindings unmarshals s expecting either a bare array or an object
// with a "findings" key. Returns ok=false on any decode problem.
func decodeFindings(s string) ([]rawFinding, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, false
	}
	var arr []rawFinding
	if err := json.Unmarshal([]byte(s), &arr); err == nil {
		return arr, true
	}
	var obj struct {
		Findings []rawFinding `json:"findings"`
	}
	if err := json.Unmarshal([]byte(s), &obj); err == nil && obj.Findings != nil {
		return obj.Findings, true
	}
	return nil, false
}

// decodePrefix feeds the decoder a growing prefix? No — json.Decoder
// reads exactly one value from the stream and ignores trailing bytes.
func decodePrefix(s string) ([]rawFinding, bool) {
	dec := json.NewDecoder(bytes.NewReader([]byte(s)))
	var arr []rawFinding
	if err := dec.Decode(&arr); err == nil {
		return arr, true
	}
	dec = json.NewDecoder(bytes.NewReader([]byte(s)))
	var obj struct {
		Findings []rawFinding `json:"findings"`
	}
	if err := dec.Decode(&obj); err == nil && obj.Findings != nil {
		return obj.Findings, true
	}
	return nil, false
}
