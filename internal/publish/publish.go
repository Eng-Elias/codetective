// Package publish defines the provider-neutral publishing contract shared
// by every SCM provider (GitHub, GitLab, ...). Providers live in their own
// subpackages and implement ProviderClient; the CLI resolves a provider
// from flags/env and drives it through this package.
package publish

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Sentinel marks our sticky comment so re-runs update it in place.
const Sentinel = "<!-- codetective-report -->"

// MaxCommentBytes is the sticky-comment size budget. Providers may
// advertise a smaller budget via Capabilities; the body is truncated to
// the smaller of the two.
const MaxCommentBytes = 60 * 1024

// Target identifies where a scan result is published. Provider-specific
// resolvers fill it from flags/env; providers interpret Owner/Repo as
// owner/name (GitHub) or namespace/project path (GitLab).
type Target struct {
	Owner     string
	Repo      string
	PR        int
	Token     string
	CommitSHA string
	Ref       string
}

// Options controls one sticky-comment publication.
type Options struct {
	// Provider names the registry provider ("github", "gitlab").
	// Empty means github — the pre-registry default.
	Provider   string
	Target     Target
	Mode       string // create|update|replace ("" = update)
	DryRun     bool
	Version    string
	ScanID     string
	APIBaseURL string
}

// Result describes what happened to the sticky comment.
type Result struct {
	Action    string // created|updated|replaced|unchanged|dry-run
	CommentID int64
	URL       string
	Body      string
	DryRun    bool
	// ScanID is the scan identifier embedded in Body. It is only
	// populated for dry-run results (live results don't echo it back).
	ScanID string
}

// StatusOptions controls one commit-status/check publication.
type StatusOptions struct {
	Target      Target
	Name        string
	State       string // pending|success|failure|error
	Description string
	TargetURL   string
	Version     string
	APIBaseURL  string
}

// Capabilities declares which optional publish surfaces a provider
// supports. Unsupported surfaces are skipped with a warning, never an
// error — the scan exit code is unaffected.
type Capabilities struct {
	Annotations bool // inline review comments on diff lines
	SARIFUpload bool // native code-scanning/SAST upload
	CommitState bool // commit status / check run
}

// CommentModes are the accepted sticky-comment modes.
var CommentModes = []string{"create", "update", "replace"}

// ValidateCommentMode normalizes mode ("" → update) and rejects unknown
// values. It returns the effective mode.
func ValidateCommentMode(mode string) (string, error) {
	if mode == "" {
		mode = "update"
	}
	switch mode {
	case "create", "update", "replace":
		return mode, nil
	}
	return "", fmt.Errorf("comment mode %q invalid — use create|update|replace", mode)
}

// ValidateTarget checks the fields every provider needs. Provider
// resolvers may enforce stricter, provider-specific checks first.
func ValidateTarget(t Target) error {
	if t.Token == "" {
		return fmt.Errorf("token missing: set the provider token env var or pass --token")
	}
	if t.Owner == "" || t.Repo == "" {
		return fmt.Errorf("repository missing: pass --repo or run in a CI context that exposes it")
	}
	if t.PR <= 0 {
		return fmt.Errorf("pull/merge request number missing: pass --pr or run in a merge-request CI context")
	}
	return nil
}

// PermissionError marks a provider rejecting a write for lack of
// permissions (e.g. forked-PR read-only tokens). Callers degrade to a
// warning instead of failing the scan.
type PermissionError struct {
	Provider string
	Err      error
}

func (e *PermissionError) Error() string {
	if e.Provider == "" {
		return e.Err.Error()
	}
	return e.Provider + ": " + e.Err.Error()
}
func (e *PermissionError) Unwrap() error { return e.Err }

// BodyMeta carries the footer fields rendered into the sticky comment.
type BodyMeta struct {
	Version   string
	ScanID    string
	CommitSHA string
}

// BuildBody wraps the markdown report with the sentinel marker, a
// version/scan/commit footer, and truncates to maxBytes (<=0 means
// MaxCommentBytes). It returns the body and the scan ID used.
func BuildBody(markdown string, meta BodyMeta, maxBytes int) (string, string) {
	version := FirstNonEmpty(meta.Version, "dev")
	scanID := meta.ScanID
	if scanID == "" {
		scanID = NewScanID()
	}
	commit := FirstNonEmpty(meta.CommitSHA, "unknown")
	if maxBytes <= 0 {
		maxBytes = MaxCommentBytes
	}
	body := Sentinel + "\n" + strings.TrimRight(markdown, "\n") +
		fmt.Sprintf("\n\n---\n<sub>codetective %s · scan `%s` · commit `%s`</sub>\n", version, scanID, commit)
	return TruncateCommentBody(body, maxBytes), scanID
}

// TruncateCommentBody shortens a comment body to maxBytes without
// splitting a <details> block awkwardly when possible.
func TruncateCommentBody(body string, maxBytes int) string {
	if maxBytes <= 0 || len(body) <= maxBytes {
		return body
	}
	note := "\n\n> ⚠️ **Report truncated** — full output exceeded the comment size budget. Run `codetective scan` locally or inspect CI logs for the complete report.\n"
	if maxBytes <= len(note)+1 {
		return TruncateText(body, maxBytes)
	}

	firstDetails := strings.Index(body, "<details")
	if firstDetails < 0 {
		return TruncateText(body, maxBytes-len(note)) + note
	}

	head := body[:firstDetails]
	rest := body[firstDetails:]
	wrapperOpen := "\n\n<details>\n<summary><b>Report details (truncated)</b></summary>\n\n"
	wrapperClose := "\n\n…\n\n</details>\n"
	available := maxBytes - len(head) - len(wrapperOpen) - len(wrapperClose) - len(note)
	if available < 512 {
		return TruncateText(body, maxBytes-len(note)) + note
	}
	return head + wrapperOpen + TruncateText(rest, available) + wrapperClose + note
}

// TruncateText truncates s to at most maxBytes on a UTF-8 boundary.
func TruncateText(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes < 0 {
		maxBytes = 0
	}
	for maxBytes > 0 && !utf8.ValidString(s[:maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

// TruncateStatusDescription keeps commit-status descriptions short;
// providers reject or truncate longer text.
func TruncateStatusDescription(s string) string {
	const max = 140
	if len(s) <= max {
		return s
	}
	return TruncateText(s, max-1) + "…"
}

// NewScanID returns a short random identifier for one scan run.
func NewScanID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// FirstNonEmpty returns the first non-empty string, or "".
func FirstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
