// Package cienv detects the CI runner and normalizes run metadata —
// run URL, commit SHA, change-request context, repo remote — independently
// of which SCM provider publishes results. It is the Jenkins/generic-CI
// counterpart to the provider env resolvers: Jenkins is the runner, not
// the PR host, so publishing still goes through internal/publish providers.
package cienv

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// ChangeRequest carries multibranch/PR-build context. Target and Source
// are branch names, not SHAs — resolve them via git after fetching
// enough history.
type ChangeRequest struct {
	ID     int    // PR number or MR iid (CHANGE_ID, PR_NUMBER, ...)
	Target string // target/base branch (CHANGE_TARGET, ...)
	Source string // source/head branch (CHANGE_BRANCH, ...)
}

// Info is a snapshot of the detected CI environment.
type Info struct {
	CI        string        // "jenkins" | "github-actions" | "gitlab-ci" | "generic" | ""
	RunURL    string        // human link back to the CI run/build
	CommitSHA string        // exact tested commit
	Ref       string        // branch/ref name when known
	Change    ChangeRequest // populated on change-request builds
	HasChange bool          // true when a PR/MR build was detected
}

// Detect names the CI system from environment markers. Order matters:
// Jenkins sets generic vars too, so it is checked before "generic".
func Detect() string {
	switch {
	case envAny("GITHUB_ACTIONS"):
		return "github-actions"
	case envAny("GITLAB_CI"):
		return "gitlab-ci"
	case envAny("JENKINS_URL", "JENKINS_HOME") || (envAny("JOB_NAME", "BUILD_NUMBER") && envAny("BUILD_URL")):
		return "jenkins"
	case envAny("CI", "CONTINUOUS_INTEGRATION", "BUILD_ID", "CI_BUILD_ID"):
		return "generic"
	}
	return ""
}

// Snapshot collects the normalized CI metadata in one pass.
func Snapshot() Info {
	info := Info{
		CI:        Detect(),
		RunURL:    RunURL(),
		CommitSHA: CommitSHA(),
		Ref:       Ref(),
	}
	info.Change, info.HasChange = DetectChange()
	return info
}

// RunURL returns a human link back to the CI run/build. Explicit
// CODETECTIVE_RUN_URL wins, then runner-specific URLs, then a generic
// CI_*_URL sweep.
func RunURL() string {
	if v := os.Getenv("CODETECTIVE_RUN_URL"); v != "" {
		return v
	}
	for _, key := range []string{
		"BUILD_URL",       // Jenkins
		"CI_PIPELINE_URL", // GitLab CI
		"CI_JOB_URL",      // GitLab CI (job-level fallback)
		"CI_BUILD_URL",    // generic
		"BUILDKITE_BUILD_URL",
		"CIRCLE_BUILD_URL",
		"TRAVIS_BUILD_WEB_URL",
	} {
		if v := os.Getenv(key); v != "" {
			return v
		}
	}
	return githubActionsRunURL()
}

func githubActionsRunURL() string {
	server := firstNonEmpty(os.Getenv("GITHUB_SERVER_URL"), "https://github.com")
	repo := os.Getenv("GITHUB_REPOSITORY")
	runID := os.Getenv("GITHUB_RUN_ID")
	if repo == "" || runID == "" {
		return ""
	}
	return strings.TrimRight(server, "/") + "/" + repo + "/actions/runs/" + runID
}

// CommitSHA returns the exact tested commit. CODETECTIVE_COMMIT_SHA is
// the explicit override; otherwise well-known CI vars in precedence
// order (Jenkins GIT_COMMIT is the checked-out head).
func CommitSHA() string {
	for _, key := range []string{
		"CODETECTIVE_COMMIT_SHA",
		"GITHUB_SHA",
		"CI_COMMIT_SHA",
		"GIT_COMMIT",
		"CI_BUILD_SHA",
		"BUILDKITE_COMMIT",
		"CIRCLE_SHA1",
		"TRAVIS_COMMIT",
	} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return ""
}

// Ref returns the branch/ref name when the CI exposes one.
func Ref() string {
	for _, key := range []string{
		"CODETECTIVE_REF",
		"GITHUB_REF",
		"CI_COMMIT_REF_NAME",
		"CHANGE_BRANCH",
		"CI_COMMIT_BRANCH",
		"BUILDKITE_BRANCH",
	} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return ""
}

// ChangeRequest detects PR/MR build context across Jenkins multibranch,
// GitLab CI, and generic shell CI. The second return is false on plain
// branch/tag builds.
func DetectChange() (ChangeRequest, bool) {
	var cr ChangeRequest
	for _, key := range []string{
		"CHANGE_ID", // Jenkins multibranch (PR/MR number)
		"PR_NUMBER",
		"MERGE_REQUEST_IID",
		"CI_MERGE_REQUEST_IID", // GitLab CI
		"CI_PULL_REQUEST_IID",
		"ghprbPullId", // Jenkins GitHub Branch Source plugin
	} {
		if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key))); err == nil && n > 0 {
			cr.ID = n
			break
		}
	}
	cr.Target = firstNonEmpty(
		os.Getenv("CHANGE_TARGET"),
		os.Getenv("CI_MERGE_REQUEST_TARGET_BRANCH_NAME"),
	)
	cr.Source = firstNonEmpty(
		os.Getenv("CHANGE_BRANCH"),
		os.Getenv("CI_MERGE_REQUEST_SOURCE_BRANCH_NAME"),
	)
	return cr, cr.ID > 0 || cr.Target != "" || cr.Source != ""
}

// RepoRemote returns the clone URL of the repository being built, from
// CI env first, then the checkout's git remote. It lets provider auto
// -detection identify the SCM host on Jenkins/generic CI where no
// GITHUB_*/GitLab-specific vars exist.
func RepoRemote(dir string) string {
	for _, key := range []string{
		"CODETECTIVE_REPO_URL",
		"GIT_URL",
		"CI_REPOSITORY_URL",
		"CI_REPO_URL",
		"CI_REPOSITORY_CLONE_URL",
		"GIT_HTTPS_URL",
	} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	if dir == "" {
		dir = "."
	}
	for _, remote := range []string{"origin", "upstream"} {
		out, err := exec.Command("git", "-C", dir, "remote", "get-url", remote).Output()
		if err == nil {
			if v := strings.TrimSpace(string(out)); v != "" {
				return v
			}
		}
	}
	return ""
}

func envAny(keys ...string) bool {
	for _, k := range keys {
		if strings.TrimSpace(os.Getenv(k)) != "" {
			return true
		}
	}
	return false
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
