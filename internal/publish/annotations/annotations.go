// Package annotations publishes findings as one batched pull-request review.
package annotations

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Eng-Elias/codetective/internal/diff"
	"github.com/Eng-Elias/codetective/internal/model"
	"github.com/Eng-Elias/codetective/internal/patch"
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
	if f.SuggestedFix != nil && strings.TrimSpace(f.SuggestedFix.Diff) != "" {
		b.WriteString("\n\n")
		b.WriteString(fixBlock(f))
	}
	return b.String()
}

// fixBlock renders the suggested patch for an inline comment. When the
// patch replaces exactly the commented line, GitHub's native
// ```suggestion syntax applies in one click; anything broader falls
// back to a collapsible unified diff.
func fixBlock(f model.Finding) string {
	diff := strings.TrimSpace(f.SuggestedFix.Diff)
	if sug, ok := suggestionForLine(f, diff); ok {
		return "```suggestion\n" + sug + "\n```"
	}
	return "<details><summary>Suggested fix</summary>\n\n```diff\n" + diff + "\n```\n</details>"
}

// suggestionForLine extracts a GitHub-applicable suggestion: the patch
// must touch only f.Path, contain a single change region, and that
// region must remove exactly the commented line — anything else can't
// be expressed as a single-line suggestion.
func suggestionForLine(f model.Finding, diff string) (string, bool) {
	if f.Line <= 0 {
		return "", false
	}
	fps, err := patch.ParseUnified(diff)
	if err != nil {
		return "", false
	}
	var target *patch.FilePatch
	for i := range fps {
		if fps[i].Path() == f.Path {
			if target != nil {
				return "", false // multiple patches for same file — ambiguous
			}
			target = &fps[i]
		}
	}
	if target == nil {
		return "", false
	}
	for _, h := range target.Hunks {
		// The commented line must fall inside this hunk's old range.
		if f.Line < h.OldStart || f.Line >= h.OldStart+h.OldCount {
			continue
		}
		// Walk the hunk tracking old-file line numbers (' ' and '-'
		// consume old lines, '+' does not), splitting change regions at
		// context lines.
		type region struct {
			startOld int
			lines    []string
		}
		var regions []region
		oldLn := h.OldStart
		for i := 0; i < len(h.Lines); {
			hl := h.Lines[i]
			if hl == "" || hl[0] == ' ' {
				oldLn++
				i++
				continue
			}
			r := region{startOld: oldLn}
			for i < len(h.Lines) {
				hl = h.Lines[i]
				if hl == "" || hl[0] == ' ' {
					break
				}
				r.lines = append(r.lines, hl)
				if hl[0] == '-' {
					oldLn++
				}
				i++
			}
			regions = append(regions, r)
		}
		if len(regions) != 1 {
			return "", false
		}
		// The single region must remove exactly the commented line; its
		// '+' lines become the suggestion body.
		ln := regions[0].startOld
		removed := 0
		var repl []string
		for _, hl := range regions[0].lines {
			if hl[0] == '-' {
				removed++
				if ln != f.Line {
					return "", false // removes a different line too
				}
				ln++
			} else {
				repl = append(repl, hl[1:])
			}
		}
		if removed != 1 {
			return "", false // pure insertion or multi-line removal
		}
		return strings.Join(repl, "\n"), true
	}
	return "", false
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
