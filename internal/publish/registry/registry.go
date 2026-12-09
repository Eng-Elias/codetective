// Package registry maps --publish provider names to their Provider
// implementations. Providers self-register from their own package init
// so this package never imports them (avoids cycles: providers import
// internal/publish, not the registry).
package registry

import (
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"

	"github.com/Eng-Elias/codetective/internal/publish"
)

// Provider is the registry-facing view of a publish backend.
type Provider struct {
	// Name is the --publish value ("github", "gitlab").
	Name string
	// Capabilities declares optional surfaces (annotations, SARIF, ...).
	Capabilities publish.Capabilities
	// ResolveTarget turns CLI overrides + CI env into a publish.Target.
	ResolveTarget func(repoFlag string, prFlag int, tokenFlag string) (publish.Target, error)
	// NewClient builds the client for a resolved target.
	NewClient func(t publish.Target, apiBaseURL, version string) (publish.ProviderClient, error)
}

var providers = map[string]Provider{}

// Register adds a provider. It panics on duplicate names or missing
// fields — both are programmer errors caught at init time.
func Register(p Provider) {
	if p.Name == "" || p.ResolveTarget == nil || p.NewClient == nil {
		panic("publish registry: provider missing name/ResolveTarget/NewClient")
	}
	if _, dup := providers[p.Name]; dup {
		panic("publish registry: duplicate provider " + p.Name)
	}
	providers[p.Name] = p
}

// Lookup returns the named provider or an error listing valid names.
func Lookup(name string) (Provider, error) {
	if p, ok := providers[name]; ok {
		return p, nil
	}
	return Provider{}, fmt.Errorf("publish provider %q unknown — use %s", name, NamesList())
}

// Names returns registered provider names sorted.
func Names() []string {
	out := make([]string, 0, len(providers))
	for name := range providers {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// NamesList renders names for error/help text ("github|gitlab").
func NamesList() string {
	names := Names()
	if len(names) == 0 {
		return "<none registered>"
	}
	out := names[0]
	for _, n := range names[1:] {
		out += "|" + n
	}
	return out
}

// Auto picks a provider from the CI environment. Order matters:
// explicit GitHub Actions markers win, then GitLab, then generic CI
// fallbacks. Returns "" when nothing is detectable.
func Auto() string {
	// GitHub Actions sets GITHUB_ACTIONS=true and GITHUB_REPOSITORY.
	if envAny("GITHUB_ACTIONS", "GITHUB_REPOSITORY", "GITHUB_EVENT_NAME") {
		if _, ok := providers["github"]; ok {
			return "github"
		}
	}
	// GitLab CI merge-request pipelines expose CI_MERGE_REQUEST_IID.
	// Branch pipelines also set CI_PROJECT_PATH but have no MR to
	// comment on, so they must not auto-select gitlab (round 1 is
	// MR-scoped; branch-pipeline artifacts are a later round).
	if os.Getenv("CI_MERGE_REQUEST_IID") != "" {
		if _, ok := providers["gitlab"]; ok {
			return "gitlab"
		}
	}
	return ""
}

// ProviderForRemote maps a git clone URL to a registered provider by
// host — github.com → "github", gitlab.com → "gitlab". It exists for
// Jenkins/generic CI where no SCM-specific env vars are set; the host
// is the only signal. Self-hosted/Enterprise hosts return "" — those
// users pass --publish explicitly. Returns "" when the provider is
// not registered.
func ProviderForRemote(rawurl string) string {
	host := remoteHost(rawurl)
	var name string
	switch {
	case host == "github.com" || strings.HasSuffix(host, ".github.com"):
		name = "github"
	case host == "gitlab.com" || strings.HasSuffix(host, ".gitlab.com"):
		name = "gitlab"
	default:
		return ""
	}
	if _, ok := providers[name]; ok {
		return name
	}
	return ""
}

// remoteHost extracts the host from https/ssh/scp-style git URLs.
func remoteHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	// scp-like syntax: git@host:owner/repo.git
	if !strings.Contains(raw, "://") {
		if i := strings.Index(raw, "@"); i >= 0 {
			rest := raw[i+1:]
			if j := strings.Index(rest, ":"); j >= 0 {
				rest = rest[:j]
			}
			return strings.ToLower(rest)
		}
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := u.Hostname()
	if host == "" && u.User != nil {
		// ssh:// URLs may carry the host in userinfo position oddly;
		// fall back to stripping scheme manually.
		rest := strings.TrimPrefix(raw, u.Scheme+"://")
		if i := strings.Index(rest, "@"); i >= 0 {
			rest = rest[i+1:]
		}
		if j := strings.Index(rest, "/"); j >= 0 {
			rest = rest[:j]
		}
		host = strings.Split(rest, ":")[0]
	}
	return strings.ToLower(host)
}

func envAny(keys ...string) bool {
	for _, k := range keys {
		if os.Getenv(k) != "" {
			return true
		}
	}
	return false
}
