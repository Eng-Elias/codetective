package cienv

import (
	"os/exec"
	"testing"
)

// clearEnv blanks every variable the package reads so tests are
// hermetic regardless of the host CI environment.
func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"GITHUB_ACTIONS", "GITHUB_REPOSITORY", "GITHUB_EVENT_NAME",
		"GITHUB_SERVER_URL", "GITHUB_RUN_ID", "GITHUB_SHA", "GITHUB_REF",
		"GITLAB_CI", "CI_MERGE_REQUEST_IID",
		"JENKINS_URL", "JENKINS_HOME", "JOB_NAME", "BUILD_NUMBER",
		"BUILD_URL", "GIT_COMMIT",
		"CI", "CONTINUOUS_INTEGRATION", "BUILD_ID", "CI_BUILD_ID",
		"CI_PIPELINE_URL", "CI_JOB_URL", "CI_BUILD_URL",
		"BUILDKITE_BUILD_URL", "CIRCLE_BUILD_URL", "TRAVIS_BUILD_WEB_URL",
		"CI_COMMIT_SHA", "CI_BUILD_SHA", "BUILDKITE_COMMIT",
		"CIRCLE_SHA1", "TRAVIS_COMMIT",
		"CI_COMMIT_REF_NAME", "CI_COMMIT_BRANCH",
		"CHANGE_ID", "CHANGE_TARGET", "CHANGE_BRANCH",
		"PR_NUMBER", "MERGE_REQUEST_IID", "CI_PULL_REQUEST_IID", "ghprbPullId",
		"CODETECTIVE_RUN_URL", "CODETECTIVE_COMMIT_SHA", "CODETECTIVE_REF",
		"CODETECTIVE_REPO_URL", "GIT_URL", "CI_REPOSITORY_URL", "CI_REPO_URL",
		"CI_REPOSITORY_CLONE_URL", "GIT_HTTPS_URL",
	} {
		t.Setenv(k, "")
	}
}

func TestDetectJenkins(t *testing.T) {
	clearEnv(t)
	t.Setenv("JENKINS_URL", "https://ci.example.com")
	t.Setenv("JOB_NAME", "repo/main")
	t.Setenv("BUILD_NUMBER", "42")
	if got := Detect(); got != "jenkins" {
		t.Fatalf("Detect() = %q, want jenkins", got)
	}
}

func TestDetectJenkinsByBuildVars(t *testing.T) {
	clearEnv(t)
	t.Setenv("JOB_NAME", "repo/PR-1")
	t.Setenv("BUILD_NUMBER", "7")
	t.Setenv("BUILD_URL", "https://ci.example.com/job/repo/job/PR-1/7/")
	if got := Detect(); got != "jenkins" {
		t.Fatalf("Detect() = %q, want jenkins", got)
	}
}

func TestDetectGitHubActions(t *testing.T) {
	clearEnv(t)
	t.Setenv("GITHUB_ACTIONS", "true")
	t.Setenv("JENKINS_URL", "https://ci.example.com") // jenkins loses to GHA
	if got := Detect(); got != "github-actions" {
		t.Fatalf("Detect() = %q, want github-actions", got)
	}
}

func TestDetectGitLabCI(t *testing.T) {
	clearEnv(t)
	t.Setenv("GITLAB_CI", "true")
	if got := Detect(); got != "gitlab-ci" {
		t.Fatalf("Detect() = %q, want gitlab-ci", got)
	}
}

func TestDetectGeneric(t *testing.T) {
	clearEnv(t)
	t.Setenv("CI", "true")
	if got := Detect(); got != "generic" {
		t.Fatalf("Detect() = %q, want generic", got)
	}
}

func TestDetectNone(t *testing.T) {
	clearEnv(t)
	if got := Detect(); got != "" {
		t.Fatalf("Detect() = %q, want empty", got)
	}
}

func TestRunURLPrecedence(t *testing.T) {
	clearEnv(t)
	t.Setenv("BUILD_URL", "https://ci.example.com/build/1")
	t.Setenv("CI_PIPELINE_URL", "https://gitlab.example.com/p/1")
	if got := RunURL(); got != "https://ci.example.com/build/1" {
		t.Fatalf("RunURL() = %q, want BUILD_URL first", got)
	}
	t.Setenv("CODETECTIVE_RUN_URL", "https://override.example.com/r")
	if got := RunURL(); got != "https://override.example.com/r" {
		t.Fatalf("RunURL() = %q, want CODETECTIVE_RUN_URL override", got)
	}
}

func TestRunURLGitHubActions(t *testing.T) {
	clearEnv(t)
	t.Setenv("GITHUB_SERVER_URL", "https://github.example.com")
	t.Setenv("GITHUB_REPOSITORY", "o/r")
	t.Setenv("GITHUB_RUN_ID", "99")
	want := "https://github.example.com/o/r/actions/runs/99"
	if got := RunURL(); got != want {
		t.Fatalf("RunURL() = %q, want %q", got, want)
	}
}

func TestCommitSHAPrecedence(t *testing.T) {
	clearEnv(t)
	t.Setenv("GIT_COMMIT", "aaa")
	t.Setenv("CI_COMMIT_SHA", "bbb")
	if got := CommitSHA(); got != "bbb" {
		t.Fatalf("CommitSHA() = %q, want CI_COMMIT_SHA before GIT_COMMIT", got)
	}
	t.Setenv("CODETECTIVE_COMMIT_SHA", "ccc")
	if got := CommitSHA(); got != "ccc" {
		t.Fatalf("CommitSHA() = %q, want CODETECTIVE_COMMIT_SHA override", got)
	}
}

func TestDetectChangeJenkinsMultibranch(t *testing.T) {
	clearEnv(t)
	t.Setenv("CHANGE_ID", "123")
	t.Setenv("CHANGE_TARGET", "main")
	t.Setenv("CHANGE_BRANCH", "feature/x")
	cr, ok := DetectChange()
	if !ok {
		t.Fatal("DetectChange() ok = false, want true")
	}
	if cr.ID != 123 || cr.Target != "main" || cr.Source != "feature/x" {
		t.Fatalf("DetectChange() = %+v", cr)
	}
}

func TestDetectChangeGitLabCI(t *testing.T) {
	clearEnv(t)
	t.Setenv("CI_MERGE_REQUEST_IID", "45")
	t.Setenv("CI_MERGE_REQUEST_TARGET_BRANCH_NAME", "dev")
	t.Setenv("CI_MERGE_REQUEST_SOURCE_BRANCH_NAME", "fix/y")
	cr, ok := DetectChange()
	if !ok || cr.ID != 45 || cr.Target != "dev" || cr.Source != "fix/y" {
		t.Fatalf("DetectChange() = %+v, %v", cr, ok)
	}
}

func TestDetectChangeBranchBuild(t *testing.T) {
	clearEnv(t)
	if _, ok := DetectChange(); ok {
		t.Fatal("DetectChange() ok = true on plain branch build")
	}
}

func TestRepoRemoteEnvFirst(t *testing.T) {
	clearEnv(t)
	t.Setenv("GIT_URL", "https://github.com/o/r.git")
	if got := RepoRemote(t.TempDir()); got != "https://github.com/o/r.git" {
		t.Fatalf("RepoRemote() = %q", got)
	}
}

func TestRepoRemoteGitFallback(t *testing.T) {
	clearEnv(t)
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	run("remote", "add", "origin", "git@gitlab.com:grp/sub/proj.git")
	if got := RepoRemote(dir); got != "git@gitlab.com:grp/sub/proj.git" {
		t.Fatalf("RepoRemote() = %q", got)
	}
}

func TestRepoRemoteMissing(t *testing.T) {
	clearEnv(t)
	if got := RepoRemote(t.TempDir()); got != "" {
		t.Fatalf("RepoRemote() = %q, want empty", got)
	}
}

func TestSnapshot(t *testing.T) {
	clearEnv(t)
	t.Setenv("JENKINS_URL", "https://ci.example.com")
	t.Setenv("BUILD_URL", "https://ci.example.com/build/9")
	t.Setenv("GIT_COMMIT", "abc123")
	t.Setenv("CHANGE_ID", "5")
	info := Snapshot()
	if info.CI != "jenkins" || info.RunURL == "" || info.CommitSHA != "abc123" || !info.HasChange {
		t.Fatalf("Snapshot() = %+v", info)
	}
	if info.Change.ID != 5 {
		t.Fatalf("Snapshot().Change = %+v", info.Change)
	}
}
