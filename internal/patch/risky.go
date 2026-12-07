package patch

import (
	"regexp"
	"strings"
)

// AddedRiskyConstructs scans the "+" lines a patch would WRITE for
// constructs that turn a bug fix into a security regression: dynamic
// execution sinks, shell invocation, unsafe deserialization, and
// credential material. 'codetective fix' uses this to flag LLM patches
// that pass syntax validation but would introduce something worse than
// the finding they resolve. Returns human-readable reasons (empty =
// clean). Only added lines are checked — context/removal lines are the
// existing code, not the patch's doing.
func AddedRiskyConstructs(diff string) []string {
	fps, err := ParseUnified(diff)
	if err != nil {
		return nil // unparseable diffs fail later at apply time anyway
	}
	var hits []string
	seen := map[string]bool{}
	for _, fp := range fps {
		for _, h := range fp.Hunks {
			for _, l := range h.Lines {
				if len(l) < 2 || l[0] != '+' || strings.HasPrefix(l, "+++") {
					continue
				}
				code := l[1:]
				for _, p := range riskyPatterns {
					if p.re.MatchString(code) {
						reason := fp.Path() + ": " + p.desc
						if !seen[reason] {
							seen[reason] = true
							hits = append(hits, reason)
						}
						break // one reason per line is enough
					}
				}
			}
		}
	}
	return hits
}

type riskyPattern struct {
	re   *regexp.Regexp
	desc string
}

// riskyPatterns target code that executes or trusts attacker-influenced
// input — the classes a "fix" should never introduce. Kept deliberately
// small and high-precision; this is a tripwire, not a SAST engine.
var riskyPatterns = []riskyPattern{
	{regexp.MustCompile(`\beval\s*\(`), "adds eval() — arbitrary code execution"},
	{regexp.MustCompile(`\bexec\s*\(`), "adds exec() — arbitrary code execution"},
	{regexp.MustCompile(`\bos\.system\s*\(`), "adds os.system() — shell command execution"},
	{regexp.MustCompile(`\bsubprocess\.(call|run|Popen|check_output|check_call)\s*\([^)]*shell\s*=\s*True`), "adds subprocess with shell=True — command injection"},
	{regexp.MustCompile(`\bpickle\.loads?\s*\(`), "adds pickle.loads — unsafe deserialization"},
	{regexp.MustCompile(`\byaml\.load\s*\([^)]*Loader\s*=\s*yaml\.Loader`), "adds yaml.load with unsafe Loader"},
	{regexp.MustCompile(`\bmarshal\.loads?\s*\(|\bunserialize\s*\(|\bObjectInputStream`), "adds unsafe deserialization"},
	{regexp.MustCompile(`\b__import__\s*\(|\bimportlib\.`), "adds dynamic import machinery"},
	{regexp.MustCompile(`(?i)\b(?:api[_-]?key|secret|password|token)\b\s*[:=]\s*["'][^"'\n]{8,}["']`), "adds a hardcoded credential literal"},
	{regexp.MustCompile(`https?://[^\s"']+\?[^\s"']*(?:key|token|secret|sig|auth)=[^\s"']+`), "adds a URL with embedded credentials"},
}
