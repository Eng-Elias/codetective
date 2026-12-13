package gitlab

import (
	"context"
	"fmt"
	"strings"

	gitlab "gitlab.com/gitlab-org/api/client-go/v2"

	"github.com/Eng-Elias/codetective/internal/diff"
	"github.com/Eng-Elias/codetective/internal/model"
	"github.com/Eng-Elias/codetective/internal/publish"
)

const (
	// maxDiscussions caps inline diff notes per run, mirroring the
	// GitHub annotations cap; overflow stays in the sticky summary.
	maxDiscussions = 50
	// discussionMarkerPrefix tags each diff note with its finding
	// fingerprint so re-runs can skip duplicates.
	discussionMarkerPrefix = "<!-- cd-fp:"
)

// DiscussionResult summarizes inline diff-note publishing.
type DiscussionResult struct {
	Posted  int
	Skipped int // off-diff, overflow, or already-discussed findings
}

// DiscussionPublisher is implemented by the GitLab client for inline
// diff notes on MR positions. Callers type-assert the
// publish.ProviderClient to this interface.
type DiscussionPublisher interface {
	PublishDiscussions(ctx context.Context, findings []model.Finding, diffMap diff.Map, version string) (DiscussionResult, error)
}

// PublishDiscussions posts one MR diff discussion per in-diff finding,
// positioned via the MR's diff refs (base/start/head SHA). Findings
// whose fingerprint already appears in an existing discussion are
// skipped so repeated pushes don't duplicate notes; everything else
// remains in the sticky summary comment.
func (c *client) PublishDiscussions(ctx context.Context, findings []model.Finding, diffMap diff.Map, version string) (DiscussionResult, error) {
	var res DiscussionResult
	if diffMap == nil {
		return res, nil
	}

	var candidates []model.Finding
	for _, f := range findings {
		if f.Path == "" || f.Line <= 0 || !diffMap.Contains(f.Path, f.Line, 0) {
			res.Skipped++
			continue
		}
		candidates = append(candidates, f)
	}
	if len(candidates) == 0 {
		return res, nil
	}

	mr, _, err := c.gl.MergeRequests.GetMergeRequest(c.projectID(), int64(c.target.MR), nil)
	if err != nil {
		return res, classifyError(err)
	}
	refs := mr.DiffRefs
	if refs.BaseSha == "" || refs.HeadSha == "" || refs.StartSha == "" {
		return res, fmt.Errorf("gitlab merge request %d has no diff refs — inline notes unavailable", c.target.MR)
	}

	existing, err := c.discussedFingerprints(ctx)
	if err != nil {
		return res, classifyError(err)
	}

	for _, f := range candidates {
		if _, dup := existing[f.Fingerprint]; dup {
			res.Skipped++
			continue
		}
		if res.Posted >= maxDiscussions {
			res.Skipped++
			continue
		}
		body := discussionBody(f, version)
		pos := &gitlab.PositionOptions{
			BaseSHA:      &refs.BaseSha,
			StartSHA:     &refs.StartSha,
			HeadSHA:      &refs.HeadSha,
			PositionType: stringPtr("text"),
			NewPath:      stringPtr(f.Path),
			OldPath:      stringPtr(f.Path),
			NewLine:      int64Ptr(int64(f.Line)),
		}
		_, _, err := c.gl.Discussions.CreateMergeRequestDiscussion(c.projectID(), int64(c.target.MR), &gitlab.CreateMergeRequestDiscussionOptions{
			Body:     &body,
			Position: pos,
		})
		if err != nil {
			return res, classifyError(err)
		}
		res.Posted++
	}
	return res, nil
}

// discussedFingerprints lists existing MR discussions and returns the
// set of finding fingerprints already noted, so re-pushes don't
// duplicate inline comments.
func (c *client) discussedFingerprints(ctx context.Context) (map[string]bool, error) {
	seen := map[string]bool{}
	perPage := int64(100)
	page := int64(1)
	for {
		discs, resp, err := c.gl.Discussions.ListMergeRequestDiscussions(c.projectID(), int64(c.target.MR), &gitlab.ListMergeRequestDiscussionsOptions{
			ListOptions: gitlab.ListOptions{PerPage: perPage, Page: page},
		})
		if err != nil {
			return nil, err
		}
		for _, d := range discs {
			for _, n := range d.Notes {
				if n.System || n.Internal {
					continue
				}
				if fp := fingerprintFromBody(n.Body); fp != "" {
					seen[fp] = true
				}
			}
		}
		if resp == nil || resp.NextPage == 0 {
			return seen, nil
		}
		page = resp.NextPage
	}
}

// fingerprintFromBody extracts the cd-fp marker payload from a note
// body, or "" when absent.
func fingerprintFromBody(body string) string {
	start := strings.Index(body, discussionMarkerPrefix)
	if start < 0 {
		return ""
	}
	rest := body[start+len(discussionMarkerPrefix):]
	end := strings.Index(rest, "-->")
	if end < 0 {
		return ""
	}
	return strings.TrimSpace(rest[:end])
}

// discussionBody renders one inline note: severity + triage-aware
// message + rule/tool provenance + a hidden fingerprint marker.
func discussionBody(f model.Finding, version string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s** %s", strings.ToUpper(string(f.Severity)), f.UserMessage())
	if len(f.RuleIDs) > 0 {
		fmt.Fprintf(&b, "\n\n<sub>rules: `%s`", strings.Join(f.RuleIDs, "`, `"))
		if len(f.Scanners) > 0 {
			fmt.Fprintf(&b, " · tools: %s", strings.Join(f.Scanners, ", "))
		}
		fmt.Fprintf(&b, " · %s</sub>", publish.FirstNonEmpty(version, "dev"))
	}
	b.WriteString("\n\n")
	b.WriteString(discussionMarkerPrefix)
	b.WriteString(f.Fingerprint)
	b.WriteString(" -->")
	return b.String()
}

func stringPtr(s string) *string { return &s }

func int64Ptr(v int64) *int64 { return &v }
