package publish

import "context"

// ProviderClient is the per-target client a provider builds from a
// resolved Target. All methods must be safe to call concurrently with
// other providers (they are not shared across providers).
type ProviderClient interface {
	// StickyComment creates or updates the single sentinel-marked
	// comment on the target PR/MR. opts.DryRun renders the body without
	// any API call.
	StickyComment(ctx context.Context, markdown string, opts Options) (Result, error)
	// Status publishes a commit status/check on opts.Target.CommitSHA.
	// State is one of pending|success|failure|error; providers map it
	// onto their native states.
	Status(ctx context.Context, opts StatusOptions) error
	// Reply posts a standalone comment on the target PR/MR — used for
	// '@codetective' command responses. Unlike StickyComment it always
	// creates a new comment.
	Reply(ctx context.Context, body string) (Result, error)
	// RunURL returns a human link back to the CI run, if known.
	RunURL() string
	// Capabilities reports which optional surfaces this client supports.
	Capabilities() Capabilities
}

// Provider describes one publish backend. ResolveTarget turns CLI
// overrides + CI env into a Target; NewClient builds the client.
type Provider interface {
	// Name is the stable identifier used by --publish ("github", "gitlab").
	Name() string
	// ResolveTarget resolves flags/env into a Target. It must not
	// require network access.
	ResolveTarget(repoFlag string, prFlag int, tokenFlag string) (Target, error)
	// NewClient builds a ProviderClient for the resolved target.
	NewClient(t Target, apiBaseURL, version string) (ProviderClient, error)
}
