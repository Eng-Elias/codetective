package github

import (
	"context"
	"errors"
	"fmt"

	gogithub "github.com/google/go-github/v93/github"
)

// StatusOptions controls one commit-status publication.
type StatusOptions struct {
	Target      Target
	Name        string
	State       string // pending|success|failure|error
	Description string
	TargetURL   string
	Version     string
	APIBaseURL  string
}

// PublishStatus creates a commit status suitable for branch-protection
// required checks. GitHub keeps the latest state per context/name.
func PublishStatus(ctx context.Context, opts StatusOptions) error {
	if opts.Name == "" {
		return errors.New("check name missing")
	}
	if opts.Target.Token == "" {
		return errors.New("github token missing: set GITHUB_TOKEN or pass --token")
	}
	if opts.Target.Owner == "" || opts.Target.Repo == "" {
		return errors.New("github repository missing: pass --repo owner/name or set GITHUB_REPOSITORY")
	}
	if opts.Target.CommitSHA == "" {
		return errors.New("commit SHA missing for status check")
	}
	switch opts.State {
	case "pending", "success", "failure", "error":
	default:
		return fmt.Errorf("status state %q invalid — use pending|success|failure|error", opts.State)
	}
	client, err := NewClient(opts.Target.Token, firstNonEmpty(opts.Version, "dev"), opts.APIBaseURL)
	if err != nil {
		return err
	}
	_, _, err = client.Repositories.CreateStatus(ctx, opts.Target.Owner, opts.Target.Repo, opts.Target.CommitSHA, gogithub.RepoStatus{
		State:       gogithub.Ptr(opts.State),
		Context:     gogithub.Ptr(opts.Name),
		Description: gogithub.Ptr(truncateStatusDescription(opts.Description)),
		TargetURL:   stringPtrOrNil(opts.TargetURL),
	})
	return err
}

func truncateStatusDescription(s string) string {
	// GitHub status descriptions are intentionally short; long text is rejected/truncated by the UI.
	const max = 140
	if len(s) <= max {
		return s
	}
	return s[:max-1] + "…"
}

func stringPtrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return gogithub.Ptr(s)
}
