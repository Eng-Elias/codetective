package sarif

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Eng-Elias/codetective/internal/model"
)

// nosemgrep-style inline suppression, enforced at parse time.
//
// opengrep honors `nosem`/`nosemgrep`/`noopengrep` comments in console
// output but its SARIF export bypasses them entirely — and codetective
// consumes SARIF only. Users reasonably expect these comments to work
// (they do in semgrep/opengrep CLI output), so we implement the same
// semantics here for every scanner:
//
//	num := compute()          // nosemgrep
//	num := compute() // nosemgrep: rule.id
//	// nosemgrep              ← comment-only line suppresses the NEXT line
//	num := compute()
//
// Matching is deliberately fail-open: unreadable files, unknown comment
// syntax, or unmatched rule ids leave the finding visible — suppression
// must never hide a real bug by accident.

var (
	// any comment marker on a line — leftmost match wins
	markerRE = regexp.MustCompile(`//|#|--|;|/\*+|<!--`)
	// line that STARTS with a comment marker (comment-only line)
	lineMarkerRE = regexp.MustCompile(`^\s*(?://|#|--|;|/\*+|\*+|<!--)`)
	// trailing comment closers stripped before parsing the marker text
	closerRE = regexp.MustCompile(`(?i)\s*(?:-->|\*/+)\s*$`)
	// the nosem word at the start of comment text
	nosemStartRE = regexp.MustCompile(`(?i)^nosem(?:grep|opengrep)?\b`)
)

// suppressNosem drops findings whose target line carries a matching
// nosemgrep comment. repoRoot resolves finding paths to source files.
func suppressNosem(findings []model.Finding, repoRoot string) []model.Finding {
	if repoRoot == "" {
		return findings
	}
	cache := map[string][]string{}
	out := findings[:0]
	for _, f := range findings {
		if f.Line > 0 && isNosemSuppressed(f, repoRoot, cache) {
			continue
		}
		out = append(out, f)
	}
	return out
}

func isNosemSuppressed(f model.Finding, repoRoot string, cache map[string][]string) bool {
	lines, ok := sourceLines(f.Path, repoRoot, cache)
	if !ok || f.Line > len(lines) {
		return false
	}
	// inline form: marker + nosem on the finding's own line
	if ids, found := nosemComment(lines[f.Line-1], false); found && idsMatch(ids, f.RuleIDs) {
		return true
	}
	// comment-only nosem line directly above the finding
	if f.Line > 1 {
		if ids, found := nosemComment(lines[f.Line-2], true); found && idsMatch(ids, f.RuleIDs) {
			return true
		}
	}
	return false
}

// nosemComment extracts a nosem directive from a source line.
// commentOnly=true requires the line to consist solely of a comment
// (used for the previous-line form). Returns the rule-id allowlist —
// nil/empty means "suppress everything on this line".
func nosemComment(line string, commentOnly bool) (ids []string, found bool) {
	var comment string
	if commentOnly {
		loc := lineMarkerRE.FindStringIndex(line)
		if loc == nil {
			return nil, false
		}
		comment = line[loc[1]:]
	} else {
		loc := markerRE.FindStringIndex(line)
		if loc == nil {
			return nil, false
		}
		comment = line[loc[1]:]
	}
	comment = closerRE.ReplaceAllString(comment, "")
	comment = strings.TrimSpace(comment)

	m := nosemStartRE.FindString(comment)
	if m == "" {
		return nil, false
	}
	rest := strings.TrimSpace(comment[len(m):])
	if rest == "" {
		return nil, true // bare marker — suppress all rules
	}
	// optional ":" or "=" then a comma/space separated id list
	rest = strings.TrimLeft(rest, ":= \t")
	if rest == "" {
		return nil, true
	}
	for _, id := range strings.FieldsFunc(rest, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	}) {
		ids = append(ids, strings.Trim(id, "."))
	}
	if len(ids) == 0 {
		return nil, true
	}
	return ids, true
}

// idsMatch reports whether a nosem id list covers any of the finding's
// rule ids. Empty list = wildcard.
func idsMatch(nosemIDs, ruleIDs []string) bool {
	if len(nosemIDs) == 0 {
		return true
	}
	for _, nid := range nosemIDs {
		for _, rid := range ruleIDs {
			if ruleIDMatch(nid, rid) {
				return true
			}
		}
	}
	return false
}

// ruleIDMatch compares a nosem id ("go.security.exec-sh-c") against a
// finding rule id ("opengrep:go.security.exec-sh-c"). Accepts exact
// matches and dot-boundary suffixes in either direction, so users can
// write the bare rule id, a partial path, or the opengrep-namespaced id.
func ruleIDMatch(nid, rid string) bool {
	if nid == "" || rid == "" {
		return false
	}
	if nid == rid {
		return true
	}
	stripped := rid
	if i := strings.Index(stripped, ":"); i >= 0 {
		stripped = stripped[i+1:]
	}
	return stripped == nid ||
		strings.HasSuffix(stripped, "."+nid) ||
		strings.HasSuffix(nid, "."+stripped) ||
		strings.HasSuffix(nid, stripped)
}

// sourceLines reads a finding's file into lines, cached per path.
// Unreadable files yield ok=false — callers fail open (no suppression).
func sourceLines(path, repoRoot string, cache map[string][]string) ([]string, bool) {
	if lines, seen := cache[path]; seen {
		return lines, lines != nil
	}
	var lines []string
	full := path
	if !filepath.IsAbs(full) {
		full = filepath.Join(repoRoot, filepath.FromSlash(path))
	}
	if data, err := os.ReadFile(full); err == nil {
		lines = strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	}
	cache[path] = lines
	return lines, lines != nil
}
