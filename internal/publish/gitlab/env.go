package gitlab

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/Eng-Elias/codetective/internal/publish"
)

// Target carries GitLab-specific publish context on top of the shared
// publish.Target. Project is the URL-encoded project id or
// namespace/project path; MR is the merge-request IID (0 on branch
// pipelines); WebURL is the human project/MR base for links.
type Target struct {
	publish.Target
	Project string
	MR      int
	WebURL  string // e.g. https://gitlab.com/group/project
}

// ResolveTarget builds a Target from flags + GitLab CI env. Flag
// overrides win over env; env wins over defaults.
//
// Env used (GitLab CI predefined variables):
//   - CI_PROJECT_PATH / CI_PROJECT_ID     → project
//   - CI_MERGE_REQUEST_IID                → MR iid (merge-request pipelines)
//   - GITLAB_TOKEN / CI_JOB_TOKEN         → token (job token can't note)
//   - CI_MERGE_REQUEST_SOURCE_BRANCH_SHA  → head SHA on MR pipelines
//   - CI_COMMIT_SHA / CI_BUILD_REF        → SHA otherwise
//   - CI_API_V4_URL / CI_SERVER_URL       → API base (…/api/v4)
//   - CI_SERVER_URL / CI_PROJECT_URL      → web URL for links
func ResolveTarget(repoFlag string, prFlag int, tokenFlag string) (Target, error) {
	t := Target{}

	project := firstNonEmpty(repoFlag, os.Getenv("CI_PROJECT_PATH"), os.Getenv("CI_PROJECT_ID"))
	if project == "" {
		return t, fmt.Errorf("gitlab project missing: pass --repo namespace/project (or numeric id) or run in GitLab CI with CI_PROJECT_PATH set")
	}
	t.Project = strings.TrimSuffix(strings.TrimSpace(project), "/")

	t.MR = prFlag
	if t.MR == 0 {
		if v := os.Getenv("CI_MERGE_REQUEST_IID"); v != "" {
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err == nil {
				t.MR = n
			}
		}
	}
	if t.MR <= 0 {
		return t, fmt.Errorf("merge request iid missing: pass --pr <iid> or run in a GitLab merge-request pipeline (CI_MERGE_REQUEST_IID)")
	}

	t.Token = firstNonEmpty(tokenFlag, os.Getenv("GITLAB_TOKEN"), os.Getenv("CI_JOB_TOKEN"), os.Getenv("PRIVATE_TOKEN"))
	if t.Token == "" {
		return t, fmt.Errorf("gitlab token missing: set GITLAB_TOKEN (project/personal access token with api scope) or pass --token; CI_JOB_TOKEN cannot post merge-request notes")
	}
	if os.Getenv("GITLAB_TOKEN") == "" && os.Getenv("CI_JOB_TOKEN") != "" && tokenFlag == "" {
		// CI_JOB_TOKEN can write pipeline artifacts but NOT MR notes.
		// Surface this early instead of a confusing 403 mid-publish.
		return t, fmt.Errorf("gitlab token is CI_JOB_TOKEN which cannot post MR notes — set GITLAB_TOKEN to a project access token (role: Developer+, scope: api) or a personal access token")
	}

	t.CommitSHA = firstNonEmpty(
		os.Getenv("CI_MERGE_REQUEST_SOURCE_BRANCH_SHA"),
		os.Getenv("CI_COMMIT_SHA"),
		os.Getenv("CI_BUILD_REF"),
	)
	t.Ref = firstNonEmpty(os.Getenv("CI_COMMIT_REF_NAME"), os.Getenv("CI_COMMIT_BRANCH"))

	t.WebURL = firstNonEmpty(os.Getenv("CI_SERVER_URL"), "https://gitlab.com")
	if v := os.Getenv("CI_PROJECT_URL"); v != "" {
		t.WebURL = strings.TrimSuffix(v, "/")
	} else if t.Project != "" {
		t.WebURL = strings.TrimSuffix(t.WebURL, "/") + "/" + t.Project
	}

	// Shared Target fields: Owner/Repo carry the project path for
	// provider-neutral code; PR carries the MR iid.
	t.Owner = ""
	t.Repo = t.Project
	t.PR = t.MR
	return t, nil
}

// APIBaseURL resolves the GitLab API v4 base. CI_API_V4_URL is already
// …/api/v4; CI_SERVER_URL needs the suffix appended.
func APIBaseURL() string {
	if v := os.Getenv("CI_API_V4_URL"); v != "" {
		return strings.TrimSuffix(v, "/")
	}
	if v := os.Getenv("CI_SERVER_URL"); v != "" {
		return strings.TrimSuffix(v, "/") + "/api/v4"
	}
	return "https://gitlab.com/api/v4"
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
