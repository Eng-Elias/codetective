package registry_test

import (
	"strings"
	"testing"

	// Provider packages self-register via init().
	_ "github.com/Eng-Elias/codetective/internal/publish/github"
	_ "github.com/Eng-Elias/codetective/internal/publish/gitlab"

	"github.com/Eng-Elias/codetective/internal/publish/registry"
)

func TestLookupKnownProviders(t *testing.T) {
	for _, name := range []string{"github", "gitlab"} {
		p, err := registry.Lookup(name)
		if err != nil {
			t.Fatalf("Lookup(%q): %v", name, err)
		}
		if p.Name != name || p.ResolveTarget == nil || p.NewClient == nil {
			t.Errorf("provider %q incomplete: %+v", name, p)
		}
	}
}

func TestLookupUnknownListsNames(t *testing.T) {
	_, err := registry.Lookup("bitbucket")
	if err == nil {
		t.Fatal("expected error for unknown provider")
	}
	for _, name := range registry.Names() {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error should list %q: %v", name, err)
		}
	}
}

func TestAutoDetectsGitHub(t *testing.T) {
	t.Setenv("GITHUB_ACTIONS", "true")
	t.Setenv("GITHUB_REPOSITORY", "o/r")
	t.Setenv("CI_MERGE_REQUEST_IID", "")
	if got := registry.Auto(); got != "github" {
		t.Errorf("Auto() = %q, want github", got)
	}
}

func TestAutoDetectsGitLabOnlyOnMRPipeline(t *testing.T) {
	t.Setenv("GITHUB_ACTIONS", "")
	t.Setenv("GITHUB_REPOSITORY", "")
	t.Setenv("GITHUB_EVENT_NAME", "")
	t.Setenv("CI_MERGE_REQUEST_IID", "")
	t.Setenv("CI_PROJECT_PATH", "g/p")
	if got := registry.Auto(); got != "" {
		t.Errorf("branch pipeline Auto() = %q, want \"\" (no MR to comment on)", got)
	}

	t.Setenv("CI_MERGE_REQUEST_IID", "5")
	if got := registry.Auto(); got != "gitlab" {
		t.Errorf("MR pipeline Auto() = %q, want gitlab", got)
	}
}

func TestAutoEmptyOutsideCI(t *testing.T) {
	for _, k := range []string{
		"GITHUB_ACTIONS", "GITHUB_REPOSITORY", "GITHUB_EVENT_NAME",
		"CI_MERGE_REQUEST_IID", "CI_PROJECT_PATH", "CI_PROJECT_ID", "GITLAB_CI",
	} {
		t.Setenv(k, "")
	}
	if got := registry.Auto(); got != "" {
		t.Errorf("Auto() outside CI = %q, want \"\"", got)
	}
}

func TestNamesSorted(t *testing.T) {
	names := registry.Names()
	if len(names) < 2 {
		t.Fatalf("expected at least 2 providers, got %v", names)
	}
	for i := 1; i < len(names); i++ {
		if names[i-1] > names[i] {
			t.Errorf("Names() not sorted: %v", names)
		}
	}
}

func TestProviderForRemote(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"https://github.com/o/r.git", "github"},
		{"https://github.com/o/r", "github"},
		{"git@github.com:o/r.git", "github"},
		{"ssh://git@github.com/o/r.git", "github"},
		{"https://gitlab.com/g/p.git", "gitlab"},
		{"git@gitlab.com:g/p.git", "gitlab"},
		{"ssh://git@gitlab.com/g/p.git", "gitlab"},
		{"https://gitlab.example.com/g/p.git", ""}, // self-hosted → explicit --publish
		{"https://github.myco.com/o/r.git", ""},    // GHE → explicit --publish
		{"https://bitbucket.org/o/r.git", ""},
		{"", ""},
		{"not a url", ""},
	}
	for _, c := range cases {
		if got := registry.ProviderForRemote(c.raw); got != c.want {
			t.Errorf("ProviderForRemote(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}
