package github

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/Eng-Elias/codetective/internal/cienv"
)

func ResolveTarget(repoFlag string, prFlag int, tokenFlag string) (Target, error) {
	target := Target{
		PR:    prFlag,
		Token: firstNonEmpty(tokenFlag, os.Getenv("GITHUB_TOKEN"), os.Getenv("CODETECTIVE_GITHUB_TOKEN")),
	}

	slug := firstNonEmpty(repoFlag, os.Getenv("CODETECTIVE_REPO"), os.Getenv("GITHUB_REPOSITORY"), repoFromCIEnv())
	if slug != "" {
		owner, repo, ok := SplitRepoSlug(slug)
		if ok {
			target.Owner = owner
			target.Repo = repo
		}
	}

	_, eventHeadSHA := prEventDetailsFromFile(os.Getenv("GITHUB_EVENT_PATH"))
	if target.PR == 0 {
		target.PR = prFromEnv()
	}
	target.CommitSHA = firstNonEmpty(eventHeadSHA, cienv.CommitSHA())
	target.Ref = cienv.Ref()

	if target.Token == "" {
		return target, fmt.Errorf("github token missing: set GITHUB_TOKEN or pass --token")
	}
	if target.Owner == "" || target.Repo == "" {
		return target, fmt.Errorf("github repository missing: pass --repo owner/name or set GITHUB_REPOSITORY")
	}
	if target.PR <= 0 {
		return target, fmt.Errorf("pull request number missing: pass --pr or run in a pull-request CI context")
	}
	return target, nil
}

func SplitRepoSlug(slug string) (string, string, bool) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return "", "", false
	}
	if strings.Contains(slug, "github.com") {
		slug = repoSlugFromURL(slug)
	}
	slug = strings.TrimSuffix(strings.TrimSuffix(slug, "/"), ".git")
	parts := strings.Split(slug, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func repoFromCIEnv() string {
	for _, key := range []string{"CI_REPOSITORY", "CI_REPO", "CI_REPOSITORY_SLUG"} {
		if value := os.Getenv(key); value != "" {
			return value
		}
	}
	for _, key := range []string{"CI_REPOSITORY_URL", "GIT_URL"} {
		if value := os.Getenv(key); value != "" {
			if slug := repoSlugFromURL(value); slug != "" {
				return slug
			}
		}
	}
	return ""
}

func repoSlugFromURL(value string) string {
	value = strings.TrimSpace(strings.TrimSuffix(value, "/"))
	idx := strings.Index(value, "github.com")
	if idx < 0 {
		return value
	}
	rest := value[idx+len("github.com"):]
	rest = strings.TrimPrefix(rest, ":")
	rest = strings.TrimPrefix(rest, "/")
	rest = strings.TrimSuffix(rest, ".git")
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return parts[0] + "/" + parts[1]
}

func prFromEnv() int {
	if n := prFromEventFile(os.Getenv("GITHUB_EVENT_PATH")); n > 0 {
		return n
	}
	if n := prFromRef(os.Getenv("GITHUB_REF")); n > 0 {
		return n
	}
	for _, key := range []string{"PR_NUMBER", "PULL_REQUEST_NUMBER", "CHANGE_ID", "CI_PULL_REQUEST", "ghprbPullId"} {
		if n := trailingInt(os.Getenv(key)); n > 0 {
			return n
		}
	}
	return 0
}

func prFromEventFile(path string) int {
	n, _ := prEventDetailsFromFile(path)
	return n
}

func prEventDetailsFromFile(path string) (int, string) {
	if path == "" {
		return 0, ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, ""
	}
	var payload struct {
		Number      int `json:"number"`
		PullRequest struct {
			Number int `json:"number"`
			Head   struct {
				SHA string `json:"sha"`
			} `json:"head"`
		} `json:"pull_request"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return 0, ""
	}
	n := payload.Number
	if n <= 0 {
		n = payload.PullRequest.Number
	}
	return n, payload.PullRequest.Head.SHA
}

var pullRefRe = regexp.MustCompile(`^refs/pull/(\d+)/(?:merge|head)$`)

func prFromRef(ref string) int {
	match := pullRefRe.FindStringSubmatch(ref)
	if len(match) != 2 {
		return 0
	}
	n, _ := strconv.Atoi(match[1])
	return n
}

var trailingIntRe = regexp.MustCompile(`(\d+)$`)

func trailingInt(value string) int {
	match := trailingIntRe.FindStringSubmatch(strings.TrimRight(strings.TrimSpace(value), "/"))
	if len(match) != 2 {
		return 0
	}
	n, _ := strconv.Atoi(match[1])
	return n
}
