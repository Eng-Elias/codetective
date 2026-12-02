package github

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	gogithub "github.com/google/go-github/v93/github"
)

const Sentinel = "<!-- codetective-report -->"
const MaxCommentBytes = 60 * 1024

type Target struct {
	Owner     string
	Repo      string
	PR        int
	Token     string
	CommitSHA string
	Ref       string
}

type Options struct {
	Target     Target
	Mode       string
	DryRun     bool
	Version    string
	ScanID     string
	APIBaseURL string
}

type Result struct {
	Action    string
	CommentID int64
	URL       string
	Body      string
	DryRun    bool
}

type PermissionError struct {
	Err error
}

func (e *PermissionError) Error() string { return e.Err.Error() }
func (e *PermissionError) Unwrap() error { return e.Err }

func PublishComment(ctx context.Context, markdown string, opts Options) (Result, error) {
	mode := opts.Mode
	if mode == "" {
		mode = "update"
	}
	switch mode {
	case "create", "update", "replace":
	default:
		return Result{}, fmt.Errorf("comment mode %q invalid — use create|update|replace", mode)
	}
	if !opts.DryRun {
		if err := validateTarget(opts.Target); err != nil {
			return Result{}, err
		}
	}

	scanID := opts.ScanID
	if scanID == "" {
		scanID = newScanID()
	}
	body := BuildBody(markdown, BodyMeta{
		Version:   firstNonEmpty(opts.Version, "dev"),
		ScanID:    scanID,
		CommitSHA: firstNonEmpty(opts.Target.CommitSHA, "unknown"),
	})
	result := Result{Body: body, DryRun: opts.DryRun}
	if opts.DryRun {
		result.Action = "dry-run"
		return result, nil
	}

	client, err := NewClient(opts.Target.Token, firstNonEmpty(opts.Version, "dev"), opts.APIBaseURL)
	if err != nil {
		return Result{}, err
	}

	sticky, err := findStickyComment(ctx, client, opts.Target)
	if err != nil {
		return Result{}, classifyAPIError(err)
	}

	request := gogithub.IssueCommentRequest{Body: body}
	create := func() (*gogithub.IssueComment, error) {
		comment, _, err := client.Issues.CreateComment(ctx, opts.Target.Owner, opts.Target.Repo, opts.Target.PR, request)
		return comment, err
	}

	switch mode {
	case "create":
		if sticky != nil {
			result.Action = "unchanged"
			result.CommentID = sticky.GetID()
			result.URL = sticky.GetHTMLURL()
			return result, nil
		}
		comment, err := create()
		if err != nil {
			return Result{}, classifyAPIError(err)
		}
		result.Action = "created"
		result.CommentID = comment.GetID()
		result.URL = comment.GetHTMLURL()
		return result, nil

	case "replace":
		action := "created"
		if sticky != nil {
			if _, err := client.Issues.DeleteComment(ctx, opts.Target.Owner, opts.Target.Repo, sticky.GetID()); err != nil {
				return Result{}, classifyAPIError(err)
			}
			action = "replaced"
		}
		comment, err := create()
		if err != nil {
			return Result{}, classifyAPIError(err)
		}
		result.Action = action
		result.CommentID = comment.GetID()
		result.URL = comment.GetHTMLURL()
		return result, nil
	}

	if sticky == nil {
		comment, err := create()
		if err != nil {
			return Result{}, classifyAPIError(err)
		}
		result.Action = "created"
		result.CommentID = comment.GetID()
		result.URL = comment.GetHTMLURL()
		return result, nil
	}
	comment, _, err := client.Issues.UpdateComment(ctx, opts.Target.Owner, opts.Target.Repo, sticky.GetID(), request)
	if err != nil {
		return Result{}, classifyAPIError(err)
	}
	result.Action = "updated"
	result.CommentID = comment.GetID()
	result.URL = comment.GetHTMLURL()
	return result, nil
}

func validateTarget(t Target) error {
	if t.Token == "" {
		return errors.New("github token missing: set GITHUB_TOKEN or pass --token")
	}
	if t.Owner == "" || t.Repo == "" {
		return errors.New("github repository missing: pass --repo owner/name or run in CI with GITHUB_REPOSITORY set")
	}
	if t.PR <= 0 {
		return errors.New("pull request number missing: pass --pr or run in a pull-request CI context")
	}
	return nil
}

// NewClient builds the shared GitHub API client used by all publishers.
func NewClient(token, version, apiBaseURL string) (*gogithub.Client, error) {
	clientOpts := []gogithub.ClientOptionsFunc{
		gogithub.WithAuthToken(token),
		gogithub.WithTimeout(30 * time.Second),
		gogithub.WithUserAgent("codetective/" + version),
	}
	if apiBaseURL != "" {
		baseURL := apiBaseURL
		clientOpts = append(clientOpts, gogithub.WithURLs(&baseURL, &baseURL))
	}
	return gogithub.NewClient(clientOpts...)
}

func findStickyComment(ctx context.Context, client *gogithub.Client, t Target) (*gogithub.IssueComment, error) {
	listOpts := &gogithub.IssueListCommentsOptions{
		ListOptions: gogithub.ListOptions{PerPage: 100},
	}
	for {
		comments, resp, err := client.Issues.ListComments(ctx, t.Owner, t.Repo, t.PR, listOpts)
		if err != nil {
			return nil, err
		}
		for _, comment := range comments {
			if strings.Contains(comment.GetBody(), Sentinel) {
				return comment, nil
			}
		}
		if resp == nil || resp.NextPage == 0 {
			return nil, nil
		}
		listOpts.Page = resp.NextPage
	}
}

func classifyAPIError(err error) error {
	var apiErr *gogithub.ErrorResponse
	if errors.As(err, &apiErr) && apiErr.Response != nil && apiErr.Response.StatusCode == http.StatusForbidden &&
		strings.Contains(strings.ToLower(apiErr.Message), "not accessible") {
		return &PermissionError{Err: err}
	}
	return err
}

type BodyMeta struct {
	Version   string
	ScanID    string
	CommitSHA string
}

func BuildBody(markdown string, meta BodyMeta) string {
	version := firstNonEmpty(meta.Version, "dev")
	scanID := meta.ScanID
	if scanID == "" {
		scanID = newScanID()
	}
	commit := firstNonEmpty(meta.CommitSHA, "unknown")
	body := Sentinel + "\n" + strings.TrimRight(markdown, "\n") +
		fmt.Sprintf("\n\n---\n<sub>codetective %s · scan `%s` · commit `%s`</sub>\n", version, scanID, commit)
	return TruncateCommentBody(body, MaxCommentBytes)
}

func TruncateCommentBody(body string, maxBytes int) string {
	if maxBytes <= 0 || len(body) <= maxBytes {
		return body
	}
	note := "\n\n> ⚠️ **Report truncated** — full output exceeded GitHub's PR-comment size budget. Run `codetective scan` locally or inspect CI logs for the complete report.\n"
	if maxBytes <= len(note)+1 {
		return truncateUTF8(body, maxBytes)
	}

	firstDetails := strings.Index(body, "<details")
	if firstDetails < 0 {
		return truncateUTF8(body, maxBytes-len(note)) + note
	}

	head := body[:firstDetails]
	rest := body[firstDetails:]
	wrapperOpen := "\n\n<details>\n<summary><b>Report details (truncated)</b></summary>\n\n"
	wrapperClose := "\n\n…\n\n</details>\n"
	available := maxBytes - len(head) - len(wrapperOpen) - len(wrapperClose) - len(note)
	if available < 512 {
		return truncateUTF8(body, maxBytes-len(note)) + note
	}
	return head + wrapperOpen + truncateUTF8(rest, available) + wrapperClose + note
}

func truncateUTF8(s string, maxBytes int) string {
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

func newScanID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
