package github

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	gogithub "github.com/google/go-github/v93/github"

	"github.com/Eng-Elias/codetective/internal/publish"
)

// Type aliases keep the historical github.* API stable while the shared
// definitions live in internal/publish for every provider.
type (
	Target        = publish.Target
	Options       = publish.Options
	Result        = publish.Result
	BodyMeta      = publish.BodyMeta
	StatusOptions = publish.StatusOptions
)

// PermissionError is kept for source compatibility; it is the shared
// publish.PermissionError.
type PermissionError = publish.PermissionError

// Sentinel is the sticky-comment marker (shared definition).
const Sentinel = publish.Sentinel

// MaxCommentBytes is the sticky-comment size budget (shared definition).
const MaxCommentBytes = publish.MaxCommentBytes

// BuildBody is the shared body builder (see publish.BuildBody).
func BuildBody(markdown string, meta BodyMeta) string {
	body, _ := publish.BuildBody(markdown, meta, MaxCommentBytes)
	return body
}

// TruncateCommentBody is the shared truncation helper.
func TruncateCommentBody(body string, maxBytes int) string {
	return publish.TruncateCommentBody(body, maxBytes)
}

func PublishComment(ctx context.Context, markdown string, opts Options) (Result, error) {
	mode, err := publish.ValidateCommentMode(opts.Mode)
	if err != nil {
		return Result{}, err
	}
	if !opts.DryRun {
		if err := validateTarget(opts.Target); err != nil {
			return Result{}, err
		}
	}

	scanID := opts.ScanID
	if scanID == "" {
		scanID = publish.NewScanID()
	}
	body, _ := publish.BuildBody(markdown, BodyMeta{
		Version:   firstNonEmpty(opts.Version, "dev"),
		ScanID:    scanID,
		CommitSHA: firstNonEmpty(opts.Target.CommitSHA, "unknown"),
	}, MaxCommentBytes)
	result := Result{Body: body, DryRun: opts.DryRun, ScanID: scanID}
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
		return &publish.PermissionError{Provider: "github", Err: err}
	}
	return err
}

func firstNonEmpty(values ...string) string {
	return publish.FirstNonEmpty(values...)
}
