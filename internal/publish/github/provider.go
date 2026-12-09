package github

import (
	"context"

	"github.com/Eng-Elias/codetective/internal/cienv"
	"github.com/Eng-Elias/codetective/internal/publish"
	"github.com/Eng-Elias/codetective/internal/publish/registry"
)

// providerName is the --publish value for GitHub.
const providerName = "github"

// CapabilitiesGitHub declares the optional surfaces GitHub supports.
var CapabilitiesGitHub = publish.Capabilities{Annotations: true, SARIFUpload: true, CommitState: true}

// client adapts the package-level GitHub publishers to publish.ProviderClient.
type client struct {
	target publish.Target
}

func init() {
	registry.Register(registry.Provider{
		Name:         providerName,
		Capabilities: CapabilitiesGitHub,
		ResolveTarget: func(repoFlag string, prFlag int, tokenFlag string) (publish.Target, error) {
			return ResolveTarget(repoFlag, prFlag, tokenFlag)
		},
		NewClient: func(t publish.Target, apiBaseURL, version string) (publish.ProviderClient, error) {
			// apiBaseURL/version travel inside publish.Options/StatusOptions
			// (APIBaseURL/Version) — the client carries only the target.
			_ = apiBaseURL
			_ = version
			return &client{target: t}, nil
		},
	})
}

// StickyComment publishes the sentinel-marked PR comment.
func (c *client) StickyComment(ctx context.Context, markdown string, opts publish.Options) (publish.Result, error) {
	opts.Target = c.target
	return PublishComment(ctx, markdown, opts)
}

// Status publishes a commit status on the target SHA.
func (c *client) Status(ctx context.Context, opts publish.StatusOptions) error {
	opts.Target = c.target
	return PublishStatus(ctx, opts)
}

// RunURL links back to the CI run when available (BUILD_URL on
// Jenkins, pipeline URL on GitLab, Actions run URL on GitHub).
func (c *client) RunURL() string { return cienv.RunURL() }

// Capabilities returns the GitHub capability set.
func (c *client) Capabilities() publish.Capabilities { return CapabilitiesGitHub }
