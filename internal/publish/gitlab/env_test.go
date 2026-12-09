package gitlab

import (
	"strings"
	"testing"
)

// clearGitLabEnv unsets every variable ResolveTarget reads so each test
// starts from a clean slate.
func clearGitLabEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"CI_PROJECT_PATH", "CI_PROJECT_ID", "CI_MERGE_REQUEST_IID",
		"GITLAB_TOKEN", "CI_JOB_TOKEN", "PRIVATE_TOKEN",
		"CI_MERGE_REQUEST_SOURCE_BRANCH_SHA", "CI_COMMIT_SHA", "CI_BUILD_REF",
		"CI_COMMIT_REF_NAME", "CI_COMMIT_BRANCH",
		"CI_SERVER_URL", "CI_PROJECT_URL", "CI_API_V4_URL",
		"CODETECTIVE_REPO", "GIT_URL", "CI_REPOSITORY_URL",
		"CHANGE_ID", "MERGE_REQUEST_IID",
		"CODETECTIVE_COMMIT_SHA", "CODETECTIVE_REF",
		"GIT_COMMIT", "GITHUB_SHA",
	} {
		t.Setenv(k, "")
	}
}

func TestResolveTargetFromEnv(t *testing.T) {
	clearGitLabEnv(t)
	t.Setenv("CI_PROJECT_PATH", "group/sub/project")
	t.Setenv("CI_MERGE_REQUEST_IID", "7")
	t.Setenv("GITLAB_TOKEN", "glpat-x")
	t.Setenv("CI_MERGE_REQUEST_SOURCE_BRANCH_SHA", "deadbeef")
	t.Setenv("CI_COMMIT_REF_NAME", "feature/x")
	t.Setenv("CI_SERVER_URL", "https://gitlab.example.com")

	got, err := ResolveTarget("", 0, "")
	if err != nil {
		t.Fatalf("ResolveTarget: %v", err)
	}
	if got.Project != "group/sub/project" || got.MR != 7 {
		t.Errorf("project/mr = %q/%d", got.Project, got.MR)
	}
	if got.Token != "glpat-x" {
		t.Errorf("token = %q", got.Token)
	}
	if got.CommitSHA != "deadbeef" || got.Ref != "feature/x" {
		t.Errorf("sha/ref = %q/%q", got.CommitSHA, got.Ref)
	}
	if got.Repo != "group/sub/project" || got.PR != 7 {
		t.Errorf("shared target repo/pr = %q/%d", got.Repo, got.PR)
	}
	if !strings.HasSuffix(got.WebURL, "group/sub/project") {
		t.Errorf("web url = %q", got.WebURL)
	}
}

func TestResolveTargetFlagOverridesWin(t *testing.T) {
	clearGitLabEnv(t)
	t.Setenv("CI_PROJECT_PATH", "env/project")
	t.Setenv("CI_MERGE_REQUEST_IID", "3")
	t.Setenv("GITLAB_TOKEN", "env-token")

	got, err := ResolveTarget("flag/project", 9, "flag-token")
	if err != nil {
		t.Fatalf("ResolveTarget: %v", err)
	}
	if got.Project != "flag/project" || got.MR != 9 || got.Token != "flag-token" {
		t.Errorf("flags did not win: %+v", got)
	}
}

func TestResolveTargetRejectsCIToken(t *testing.T) {
	clearGitLabEnv(t)
	t.Setenv("CI_PROJECT_PATH", "group/sub/project")
	t.Setenv("CI_MERGE_REQUEST_IID", "7")
	t.Setenv("CI_JOB_TOKEN", "job-token")

	_, err := ResolveTarget("", 0, "")
	if err == nil {
		t.Fatal("expected error for CI_JOB_TOKEN-only auth")
	}
	if !strings.Contains(err.Error(), "GITLAB_TOKEN") {
		t.Errorf("error should point at GITLAB_TOKEN: %v", err)
	}
}

func TestResolveTargetMissingMR(t *testing.T) {
	clearGitLabEnv(t)
	t.Setenv("CI_PROJECT_PATH", "group/sub/project")
	t.Setenv("GITLAB_TOKEN", "glpat-x")

	if _, err := ResolveTarget("", 0, ""); err == nil {
		t.Fatal("expected error when MR iid is missing")
	}
}

func TestResolveTargetMissingProject(t *testing.T) {
	clearGitLabEnv(t)
	if _, err := ResolveTarget("", 0, ""); err == nil {
		t.Fatal("expected error when project is missing")
	}
}

func TestResolveTargetTokenMatrix(t *testing.T) {
	base := func(t *testing.T) {
		clearGitLabEnv(t)
		t.Setenv("CI_PROJECT_PATH", "group/sub/project")
		t.Setenv("CI_MERGE_REQUEST_IID", "7")
	}

	t.Run("private token beats job token", func(t *testing.T) {
		base(t)
		t.Setenv("PRIVATE_TOKEN", "pat-x")
		t.Setenv("CI_JOB_TOKEN", "job-x")
		got, err := ResolveTarget("", 0, "")
		if err != nil {
			t.Fatalf("ResolveTarget: %v", err)
		}
		if got.Token != "pat-x" {
			t.Errorf("token = %q, want pat-x", got.Token)
		}
	})

	t.Run("gitlab token beats job token", func(t *testing.T) {
		base(t)
		t.Setenv("GITLAB_TOKEN", "glpat-x")
		t.Setenv("CI_JOB_TOKEN", "job-x")
		got, err := ResolveTarget("", 0, "")
		if err != nil {
			t.Fatalf("ResolveTarget: %v", err)
		}
		if got.Token != "glpat-x" {
			t.Errorf("token = %q, want glpat-x", got.Token)
		}
	})

	t.Run("explicit flag beats all env", func(t *testing.T) {
		base(t)
		t.Setenv("GITLAB_TOKEN", "glpat-x")
		t.Setenv("CI_JOB_TOKEN", "job-x")
		got, err := ResolveTarget("", 0, "flag-token")
		if err != nil {
			t.Fatalf("ResolveTarget: %v", err)
		}
		if got.Token != "flag-token" {
			t.Errorf("token = %q, want flag-token", got.Token)
		}
	})

	t.Run("job token alone is rejected", func(t *testing.T) {
		base(t)
		t.Setenv("CI_JOB_TOKEN", "job-x")
		if _, err := ResolveTarget("", 0, ""); err == nil {
			t.Fatal("expected CI_JOB_TOKEN rejection")
		}
	})
}

func TestAPIBaseURL(t *testing.T) {
	clearGitLabEnv(t)
	if got := APIBaseURL(); got != "https://gitlab.com/api/v4" {
		t.Errorf("default APIBaseURL = %q", got)
	}
	t.Setenv("CI_SERVER_URL", "https://gitlab.example.com/")
	if got := APIBaseURL(); got != "https://gitlab.example.com/api/v4" {
		t.Errorf("CI_SERVER_URL APIBaseURL = %q", got)
	}
	t.Setenv("CI_API_V4_URL", "https://gitlab.example.com/api/v4")
	if got := APIBaseURL(); got != "https://gitlab.example.com/api/v4" {
		t.Errorf("CI_API_V4_URL APIBaseURL = %q", got)
	}
}

func TestResolveTargetJenkinsStyle(t *testing.T) {
	clearGitLabEnv(t)
	// Jenkins multibranch + git remote URL → project path, CHANGE_ID → MR iid.
	t.Setenv("GIT_URL", "https://gitlab.com/group/sub/proj.git")
	t.Setenv("CHANGE_ID", "77")
	t.Setenv("GIT_COMMIT", "c0ffee")
	t.Setenv("GITLAB_TOKEN", "glpat-x")
	t.Setenv("BUILD_URL", "https://ci.example.com/build/1")
	got, err := ResolveTarget("", 0, "")
	if err != nil {
		t.Fatalf("ResolveTarget: %v", err)
	}
	if got.Project != "group/sub/proj" {
		t.Errorf("Project = %q, want group/sub/proj", got.Project)
	}
	if got.MR != 77 {
		t.Errorf("MR = %d, want 77", got.MR)
	}
	if got.CommitSHA != "c0ffee" {
		t.Errorf("CommitSHA = %q, want c0ffee", got.CommitSHA)
	}
	if got.WebURL != "https://gitlab.com/group/sub/proj" {
		t.Errorf("WebURL = %q", got.WebURL)
	}
}

func TestResolveTargetRemoteFlagSCPStyle(t *testing.T) {
	clearGitLabEnv(t)
	t.Setenv("GITLAB_TOKEN", "glpat-x")
	got, err := ResolveTarget("git@gitlab.com:grp/proj.git", 3, "")
	if err != nil {
		t.Fatalf("ResolveTarget: %v", err)
	}
	if got.Project != "grp/proj" {
		t.Errorf("Project = %q, want grp/proj", got.Project)
	}
	if got.MR != 3 {
		t.Errorf("MR = %d, want 3", got.MR)
	}
}

func TestResolveTargetSelfHostedRemote(t *testing.T) {
	clearGitLabEnv(t)
	t.Setenv("GITLAB_TOKEN", "glpat-x")
	got, err := ResolveTarget("https://gitlab.example.com:8443/grp/proj.git", 1, "")
	if err != nil {
		t.Fatalf("ResolveTarget: %v", err)
	}
	if got.Project != "grp/proj" {
		t.Errorf("Project = %q, want grp/proj", got.Project)
	}
	if got.WebURL != "https://gitlab.example.com:8443/grp/proj" {
		t.Errorf("WebURL = %q (port must survive)", got.WebURL)
	}
}

func TestSplitRemoteURL(t *testing.T) {
	cases := []struct {
		raw        string
		host, path string
		ok         bool
	}{
		{"https://gitlab.com/g/p.git", "gitlab.com", "g/p", true},
		{"https://gitlab.com/g/p", "gitlab.com", "g/p", true},
		{"git@gitlab.com:g/p.git", "gitlab.com", "g/p", true},
		{"ssh://git@gitlab.com/g/p.git", "gitlab.com", "g/p", true},
		{"https://gitlab.example.com:8443/grp/proj.git", "gitlab.example.com:8443", "grp/proj", true},
		{"group/sub/project", "", "", false},
		{"12345", "", "", false},
		{"", "", "", false},
	}
	for _, c := range cases {
		host, path, ok := splitRemoteURL(c.raw)
		if host != c.host || path != c.path || ok != c.ok {
			t.Errorf("splitRemoteURL(%q) = (%q,%q,%v), want (%q,%q,%v)",
				c.raw, host, path, ok, c.host, c.path, c.ok)
		}
	}
}
