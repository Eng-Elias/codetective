package gitlab

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	gitlab "gitlab.com/gitlab-org/api/client-go/v2"

	"github.com/Eng-Elias/codetective/internal/cienv"
	"github.com/Eng-Elias/codetective/internal/publish"
	"github.com/Eng-Elias/codetective/internal/publish/registry"
)

// providerName is the --publish value for GitLab.
const providerName = "gitlab"

// CapabilitiesGitLab declares the optional surfaces GitLab supports.
// GitLab has no SARIF/code-scanning upload; inline findings go out as
// MR diff discussions instead of a batched review.
var CapabilitiesGitLab = publish.Capabilities{Annotations: true, SARIFUpload: false, CommitState: true}

// client adapts the GitLab API to publish.ProviderClient.
type client struct {
	target Target
	gl     *gitlab.Client
}

func init() {
	registry.Register(registry.Provider{
		Name:         providerName,
		Capabilities: CapabilitiesGitLab,
		ResolveTarget: func(repoFlag string, prFlag int, tokenFlag string) (publish.Target, error) {
			t, err := ResolveTarget(repoFlag, prFlag, tokenFlag)
			if err != nil {
				return publish.Target{}, err
			}
			return t.Target, nil
		},
		NewClient: func(t publish.Target, apiBaseURL, version string) (publish.ProviderClient, error) {
			return newClient(t, apiBaseURL, version)
		},
	})
}

// newClient builds a GitLab client. The shared publish.Target only
// carries Owner/Repo/PR/Token/SHA/Ref, so we re-resolve the GitLab-
// specific fields (project path, MR iid, web URL) from env — ResolveTarget
// is cheap and side-effect free. Explicit target fields override env.
func newClient(t publish.Target, apiBaseURL, version string) (publish.ProviderClient, error) {
	gt, err := ResolveTarget("", 0, "")
	if err != nil {
		// Outside GitLab CI (or with partial env) fall back to the
		// shared target alone.
		gt = Target{Target: t, Project: t.Repo, MR: t.PR}
	}
	if t.Token != "" {
		gt.Token = t.Token
	}
	if t.CommitSHA != "" {
		gt.CommitSHA = t.CommitSHA
	}
	if t.Repo != "" {
		gt.Project = t.Repo
		gt.Repo = t.Repo
	}
	if t.PR > 0 {
		gt.MR = t.PR
		gt.PR = t.PR
	}

	base := apiBaseURL
	if base == "" {
		base = APIBaseURL()
	}
	opts := []gitlab.ClientOptionFunc{
		gitlab.WithBaseURL(base),
		gitlab.WithUserAgent("codetective/" + publish.FirstNonEmpty(version, "dev")),
		gitlab.WithoutRetries(),
	}
	gl, err := gitlab.NewClient(gt.Token, opts...)
	if err != nil {
		return nil, fmt.Errorf("gitlab client: %w", err)
	}
	return &client{target: gt, gl: gl}, nil
}

// StickyComment publishes the sentinel-marked MR note.
func (c *client) StickyComment(ctx context.Context, markdown string, opts publish.Options) (publish.Result, error) {
	mode, err := publish.ValidateCommentMode(opts.Mode)
	if err != nil {
		return publish.Result{}, err
	}
	if !opts.DryRun {
		if err := validateTarget(c.target); err != nil {
			return publish.Result{}, err
		}
	}

	scanID := opts.ScanID
	if scanID == "" {
		scanID = publish.NewScanID()
	}
	body, _ := publish.BuildBody(markdown, publish.BodyMeta{
		Version:   publish.FirstNonEmpty(opts.Version, "dev"),
		ScanID:    scanID,
		CommitSHA: publish.FirstNonEmpty(c.target.CommitSHA, "unknown"),
	}, publish.MaxCommentBytes)
	result := publish.Result{Body: body, DryRun: opts.DryRun, ScanID: scanID}
	if opts.DryRun {
		result.Action = "dry-run"
		return result, nil
	}

	sticky, err := c.findStickyNote(ctx)
	if err != nil {
		return publish.Result{}, classifyError(err)
	}

	switch mode {
	case "create":
		if sticky != nil {
			result.Action = "unchanged"
			result.CommentID = sticky.ID
			result.URL = c.noteURL(sticky.ID)
			return result, nil
		}
		note, err := c.createNote(ctx, body)
		if err != nil {
			return publish.Result{}, classifyError(err)
		}
		result.Action = "created"
		result.CommentID = note.ID
		result.URL = c.noteURL(note.ID)
		return result, nil

	case "replace":
		action := "created"
		if sticky != nil {
			if _, err := c.gl.Notes.DeleteMergeRequestNote(c.projectID(), int64(c.target.MR), sticky.ID); err != nil {
				return publish.Result{}, classifyError(err)
			}
			action = "replaced"
		}
		note, err := c.createNote(ctx, body)
		if err != nil {
			return publish.Result{}, classifyError(err)
		}
		result.Action = action
		result.CommentID = note.ID
		result.URL = c.noteURL(note.ID)
		return result, nil
	}

	// update (default)
	if sticky == nil {
		note, err := c.createNote(ctx, body)
		if err != nil {
			return publish.Result{}, classifyError(err)
		}
		result.Action = "created"
		result.CommentID = note.ID
		result.URL = c.noteURL(note.ID)
		return result, nil
	}
	note, _, err := c.gl.Notes.UpdateMergeRequestNote(c.projectID(), int64(c.target.MR), sticky.ID, &gitlab.UpdateMergeRequestNoteOptions{Body: &body})
	if err != nil {
		return publish.Result{}, classifyError(err)
	}
	result.Action = "updated"
	result.CommentID = note.ID
	result.URL = c.noteURL(note.ID)
	return result, nil
}

// Status publishes a commit status on the target SHA.
func (c *client) Status(ctx context.Context, opts publish.StatusOptions) error {
	if opts.Target.CommitSHA == "" {
		opts.Target.CommitSHA = c.target.CommitSHA
	}
	if opts.Target.CommitSHA == "" {
		return errors.New("commit SHA missing for gitlab commit status")
	}
	state, err := gitlabState(opts.State)
	if err != nil {
		return err
	}
	name := publish.FirstNonEmpty(opts.Name, "codetective")
	desc := publish.TruncateStatusDescription(opts.Description)
	ref := publish.FirstNonEmpty(opts.Target.Ref, c.target.Ref)
	_, _, err = c.gl.Commits.SetCommitStatus(c.projectID(), opts.Target.CommitSHA, &gitlab.SetCommitStatusOptions{
		State:       state,
		Name:        &name,
		Description: &desc,
		TargetURL:   stringPtrOrNil(opts.TargetURL),
		Ref:         stringPtrOrNil(ref),
	})
	return err
}

// RunURL links back to the CI run when available (BUILD_URL on
// Jenkins, pipeline URL on GitLab, Actions run URL on GitHub).
func (c *client) RunURL() string { return cienv.RunURL() }

// Reply posts a standalone MR note (command responses) — always a new
// note, unlike the sentinel-managed sticky note.
func (c *client) Reply(ctx context.Context, body string) (publish.Result, error) {
	note, _, err := c.gl.Notes.CreateMergeRequestNote(c.projectID(), int64(c.target.MR),
		&gitlab.CreateMergeRequestNoteOptions{Body: &body})
	if err != nil {
		return publish.Result{}, classifyError(err)
	}
	return publish.Result{Action: "reply", Body: body, CommentID: note.ID}, nil
}

// Capabilities returns the GitLab capability set.
func (c *client) Capabilities() publish.Capabilities { return CapabilitiesGitLab }

// findStickyNote pages through MR notes and returns the first whose body
// contains the sentinel marker. Internal/system notes are skipped.
func (c *client) findStickyNote(ctx context.Context) (*gitlab.Note, error) {
	perPage := int64(100)
	page := int64(1)
	for {
		opts := &gitlab.ListMergeRequestNotesOptions{
			ListOptions: gitlab.ListOptions{PerPage: perPage, Page: page},
		}
		notes, resp, err := c.gl.Notes.ListMergeRequestNotes(c.projectID(), int64(c.target.MR), opts)
		if err != nil {
			return nil, err
		}
		for _, n := range notes {
			if n.System || n.Internal {
				continue
			}
			if strings.Contains(n.Body, publish.Sentinel) {
				return n, nil
			}
		}
		if resp == nil || resp.NextPage == 0 {
			return nil, nil
		}
		page = resp.NextPage
	}
}

func (c *client) createNote(ctx context.Context, body string) (*gitlab.Note, error) {
	// Pin the note to the MR diff head so GitLab positions it correctly.
	headSHA := c.target.CommitSHA
	opts := &gitlab.CreateMergeRequestNoteOptions{Body: &body}
	if headSHA != "" {
		opts.MergeRequestDiffHeadSHA = &headSHA
	}
	note, _, err := c.gl.Notes.CreateMergeRequestNote(c.projectID(), int64(c.target.MR), opts)
	return note, err
}

func (c *client) projectID() any {
	// The client-go methods wrap pid in ProjectID themselves, which
	// PathEscape()s "group/sub/project" into a single API path segment.
	return c.target.Project
}

func (c *client) noteURL(id int64) string {
	base := strings.TrimSuffix(c.target.WebURL, "/")
	if base == "" {
		return ""
	}
	return fmt.Sprintf("%s/-/merge_requests/%d#note_%d", base, c.target.MR, id)
}

func validateTarget(t Target) error {
	if t.Token == "" {
		return errors.New("gitlab token missing: set GITLAB_TOKEN or pass --token")
	}
	if t.Project == "" {
		return errors.New("gitlab project missing: pass --repo namespace/project or set CI_PROJECT_PATH")
	}
	if t.MR <= 0 {
		return errors.New("merge request iid missing: pass --pr or run in a merge-request pipeline")
	}
	return nil
}

// gitlabState maps the provider-neutral status state onto GitLab's
// commit-status states. GitLab has no "error"; it maps to "failed".
func gitlabState(state string) (gitlab.BuildStateValue, error) {
	switch state {
	case "pending":
		return gitlab.Pending, nil
	case "success":
		return gitlab.Success, nil
	case "failure", "error":
		return gitlab.Failed, nil
	default:
		return "", fmt.Errorf("status state %q invalid — use pending|success|failure|error", state)
	}
}

func classifyError(err error) error {
	var apiErr *gitlab.ErrorResponse
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusForbidden, http.StatusUnauthorized:
			return &publish.PermissionError{Provider: "gitlab", Err: err}
		}
	}
	return err
}

func stringPtrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
