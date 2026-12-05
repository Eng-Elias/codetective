// Package annotations publishes findings as one batched pull-request review.
package annotations

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Eng-Elias/codetective/internal/diff"
	"github.com/Eng-Elias/codetective/internal/model"
	ghpublish "github.com/Eng-Elias/codetective/internal/publish/github"
	gogithub "github.com/google/go-github/v93/github"
)

const DefaultMaxComments = 50

type Options struct {
	Target      ghpublish.Target
	Version     string
	APIBaseURL  string
	MaxComments int
}

type Result struct {
	ReviewID int64
	URL      string
	Posted   int
	Skipped  int
}

// PublishReview creates one review containing all in-diff finding comments.
// line+side coordinates are file line numbers on the RIGHT side, not legacy
// hunk-relative positions. diffMap is the source of truth for whether a line
// is in the PR diff; off-diff findings are intentionally left to the sticky
// summary comment.
func PublishReview(ctx context.Context, findings []model.Finding, diffMap diff.Map, opts Options) (Result, error) {
	if err := validateTarget(opts.Target); err != nil {
		return Result{}, err
	}
	maxComments := opts.MaxComments
	if maxComments <= 0 {
		maxComments = DefaultMaxComments
	}
	result := Result{}
	if diffMap == nil {
		result.Skipped = len(findings)
		return result, nil
	}

	comments := make([]*gogithub.DraftReviewComment, 0, min(len(findings), maxComments))
	for _, finding := range findings {
		if len(comments) >= maxComments || !inDiff(finding, diffMap) {
			result.Skipped++
			continue
		}
		comments = append(comments, &gogithub.DraftReviewComment{
			Path: gogithub.Ptr(finding.Path),
			Line: gogithub.Ptr(finding.Line),
			Side: gogithub.Ptr("RIGHT"),
			Body: gogithub.Ptr(commentBody(finding)),
		})
	}
	if len(comments) == 0 {
		return result, nil
	}

	client, err := ghpublish.NewClient(opts.Target.Token, firstNonEmpty(opts.Version, "dev"), opts.APIBaseURL)
	if err != nil {
		return Result{}, err
	}
	body := fmt.Sprintf("codetective: %d inline finding(s)", len(comments))
	event := "COMMENT"
	request := &gogithub.PullRequestReviewRequest{
		Body:     &body,
		Event:    &event,
		Comments: comments,
	}
	if opts.Target.CommitSHA != "" {
		request.CommitID = gogithub.Ptr(opts.Target.CommitSHA)
	}
	review, _, err := client.PullRequests.CreateReview(ctx, opts.Target.Owner, opts.Target.Repo, opts.Target.PR, request)
	if err != nil {
		return Result{}, err
	}
	result.Posted = len(comments)
	result.ReviewID = review.GetID()
	result.URL = review.GetHTMLURL()
	return result, nil
}

func inDiff(f model.Finding, diffMap diff.Map) bool {
	if f.Path == "" || f.Line <= 0 {
		return false
	}
	return diffMap.Contains(f.Path, f.Line, 0)
}

func commentBody(f model.Finding) string {
	var b strings.Builder
	// Triage-composed comment wins over the raw scanner message.
	fmt.Fprintf(&b, "**%s** %s", strings.ToUpper(string(f.Severity)), f.UserMessage())
	if len(f.RuleIDs) > 0 {
		fmt.Fprintf(&b, "\n\n<sub>rules: `%s`", strings.Join(f.RuleIDs, "`, `"))
		if len(f.Scanners) > 0 {
			fmt.Fprintf(&b, " · tools: %s", strings.Join(f.Scanners, ", "))
		}
		fmt.Fprintf(&b, " · %s</sub>", f.Fingerprint)
	}
	return b.String()
}

func validateTarget(t ghpublish.Target) error {
	if t.Token == "" {
		return errors.New("github token missing: set GITHUB_TOKEN or pass --token")
	}
	if t.Owner == "" || t.Repo == "" {
		return errors.New("github repository missing: pass --repo owner/name or set GITHUB_REPOSITORY")
	}
	if t.PR <= 0 {
		return errors.New("pull request number missing: pass --pr or run in a pull-request CI context")
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
