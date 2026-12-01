package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

type commentRequest struct {
	Body string `json:"body"`
}

func testTarget() Target {
	return Target{Owner: "octo", Repo: "repo", PR: 4, Token: "test-token", CommitSHA: "abc123"}
}

func testOptions(server *httptest.Server) Options {
	return Options{
		Target:     testTarget(),
		Mode:       "update",
		Version:    "v0.3-test",
		ScanID:     "scan123",
		APIBaseURL: server.URL,
	}
}

func TestPublishCommentCreatesStickyComment(t *testing.T) {
	var gotAuth, gotBody string
	var posts int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/repo/issues/4/comments":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/octo/repo/issues/4/comments":
			posts++
			gotAuth = r.Header.Get("Authorization")
			var req commentRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			gotBody = req.Body
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 10, "body": req.Body, "html_url": "https://github.test/comment/10"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	result, err := PublishComment(context.Background(), "## 🔍 Scan Report\n\n✅ No findings.\n", testOptions(server))
	if err != nil {
		t.Fatalf("PublishComment: %v", err)
	}
	if result.Action != "created" || result.CommentID != 10 {
		t.Fatalf("result = %+v, want created comment 10", result)
	}
	if posts != 1 {
		t.Fatalf("POST count = %d, want 1", posts)
	}
	if gotAuth != "Bearer test-token" {
		t.Errorf("Authorization = %q, want bearer token", gotAuth)
	}
	if !strings.Contains(gotBody, Sentinel) {
		t.Error("comment body missing sentinel")
	}
	if !strings.Contains(gotBody, "scan `scan123`") || !strings.Contains(gotBody, "commit `abc123`") {
		t.Errorf("comment body missing footer metadata: %q", gotBody)
	}
}

func TestPublishCommentUpdatesExistingStickyComment(t *testing.T) {
	var patchCount, postCount int
	var gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/repo/issues/4/comments":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":       55,
				"body":     Sentinel + " old report",
				"html_url": "https://github.test/comment/55",
			}})
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/octo/repo/issues/comments/55":
			patchCount++
			var req commentRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			gotBody = req.Body
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 55, "body": req.Body, "html_url": "https://github.test/comment/55"})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/octo/repo/issues/4/comments":
			postCount++
			http.Error(w, "unexpected post", http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	result, err := PublishComment(context.Background(), "## 🔍 Scan Report\n\nnew report\n", testOptions(server))
	if err != nil {
		t.Fatalf("PublishComment: %v", err)
	}
	if result.Action != "updated" || result.CommentID != 55 {
		t.Fatalf("result = %+v, want updated comment 55", result)
	}
	if patchCount != 1 || postCount != 0 {
		t.Fatalf("PATCH=%d POST=%d, want PATCH=1 POST=0", patchCount, postCount)
	}
	if !strings.Contains(gotBody, "new report") {
		t.Errorf("updated body missing new report: %q", gotBody)
	}
}

func TestPublishCommentCreateModeDoesNotUpdateExisting(t *testing.T) {
	var patchCount, postCount int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/repo/issues/4/comments":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 55, "body": Sentinel + " old", "html_url": "https://github.test/comment/55"}})
		case r.Method == http.MethodPatch:
			patchCount++
			http.Error(w, "unexpected patch", http.StatusBadRequest)
		case r.Method == http.MethodPost:
			postCount++
			http.Error(w, "unexpected post", http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	opts := testOptions(server)
	opts.Mode = "create"
	result, err := PublishComment(context.Background(), "new report", opts)
	if err != nil {
		t.Fatalf("PublishComment: %v", err)
	}
	if result.Action != "unchanged" || result.CommentID != 55 {
		t.Errorf("result = %+v, want unchanged existing comment", result)
	}
	if patchCount != 0 || postCount != 0 {
		t.Errorf("PATCH=%d POST=%d, want no writes", patchCount, postCount)
	}
}

func TestPublishCommentReplaceModeDeletesThenCreates(t *testing.T) {
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/repo/issues/4/comments":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 55, "body": Sentinel + " old"}})
		case r.Method == http.MethodDelete && r.URL.Path == "/repos/octo/repo/issues/comments/55":
			calls = append(calls, "delete")
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/repos/octo/repo/issues/4/comments":
			calls = append(calls, "create")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 56, "body": "new"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	opts := testOptions(server)
	opts.Mode = "replace"
	result, err := PublishComment(context.Background(), "new report", opts)
	if err != nil {
		t.Fatalf("PublishComment: %v", err)
	}
	if result.Action != "replaced" || result.CommentID != 56 {
		t.Errorf("result = %+v, want replaced with comment 56", result)
	}
	if len(calls) != 2 || calls[0] != "delete" || calls[1] != "create" {
		t.Errorf("calls = %v, want [delete create]", calls)
	}
}

func TestPublishCommentTwoRunsStayOneStickyComment(t *testing.T) {
	type storedComment struct {
		ID   int64  `json:"id"`
		Body string `json:"body"`
	}
	comments := []storedComment{}
	var nextID int64 = 1
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/repo/issues/4/comments":
			_ = json.NewEncoder(w).Encode(comments)
		case r.Method == http.MethodPost && r.URL.Path == "/repos/octo/repo/issues/4/comments":
			var req commentRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			comment := storedComment{ID: nextID, Body: req.Body}
			nextID++
			comments = append(comments, comment)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(comment)
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/octo/repo/issues/comments/1":
			var req commentRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			comments[0].Body = req.Body
			_ = json.NewEncoder(w).Encode(comments[0])
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	opts := testOptions(server)
	if _, err := PublishComment(context.Background(), "first report", opts); err != nil {
		t.Fatalf("first publish: %v", err)
	}
	if _, err := PublishComment(context.Background(), "latest report", opts); err != nil {
		t.Fatalf("second publish: %v", err)
	}
	if len(comments) != 1 {
		t.Fatalf("comment count = %d, want exactly one sticky comment", len(comments))
	}
	if !strings.Contains(comments[0].Body, "latest report") || strings.Contains(comments[0].Body, "first report") {
		t.Errorf("sticky comment did not replace body with latest report: %q", comments[0].Body)
	}
}

func TestPublishCommentTruncatesLargeBody(t *testing.T) {
	var gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/repo/issues/4/comments":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/octo/repo/issues/4/comments":
			var req commentRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			gotBody = req.Body
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 11, "body": req.Body})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	markdown := "## 🔍 Scan Report\n\n| Category | Critical | High | Medium | Low |\n|---|---|---|---|---|\n| Security | 0 | 1000 | 0 | 0 |\n\n" +
		"<details open>\n<summary><b>Security</b></summary>\n\n" + strings.Repeat("- **HIGH** `x.go:1` — finding é\n", 5000) + "</details>\n"
	result, err := PublishComment(context.Background(), markdown, testOptions(server))
	if err != nil {
		t.Fatalf("PublishComment: %v", err)
	}
	if len(gotBody) > MaxCommentBytes {
		t.Fatalf("posted body length = %d, want <= %d", len(gotBody), MaxCommentBytes)
	}
	if len(result.Body) != len(gotBody) {
		t.Errorf("result body length = %d, posted body length = %d", len(result.Body), len(gotBody))
	}
	for _, want := range []string{"| Security | 0 | 1000 | 0 | 0 |", "Report details (truncated)", "Report truncated"} {
		if !strings.Contains(gotBody, want) {
			t.Errorf("truncated body missing %q", want)
		}
	}
	if !utf8.ValidString(gotBody) {
		t.Error("truncated body is not valid UTF-8")
	}
}

func TestPublishCommentMissingToken(t *testing.T) {
	target := testTarget()
	target.Token = ""
	_, err := PublishComment(context.Background(), "report", Options{Target: target})
	if err == nil || !strings.Contains(err.Error(), "GITHUB_TOKEN") {
		t.Fatalf("missing token error = %v, want clear GITHUB_TOKEN message", err)
	}
}

func TestPublishCommentDryRunDoesNotRequireTarget(t *testing.T) {
	result, err := PublishComment(context.Background(), "report", Options{DryRun: true, ScanID: "scan123"})
	if err != nil {
		t.Fatalf("dry-run PublishComment: %v", err)
	}
	if result.Action != "dry-run" || !strings.Contains(result.Body, Sentinel) {
		t.Errorf("unexpected dry-run result: %+v", result)
	}
}

func TestPublishCommentPermissionError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "Resource not accessible by integration"})
	}))
	defer server.Close()

	_, err := PublishComment(context.Background(), "report", testOptions(server))
	var permErr *PermissionError
	if err == nil || !errors.As(err, &permErr) {
		t.Fatalf("error = %T %v, want PermissionError", err, err)
	}
}

func TestResolveTargetFromGitHubActionsEnv(t *testing.T) {
	clearCIEnv(t)
	eventPath := filepath.Join(t.TempDir(), "event.json")
	if err := os.WriteFile(eventPath, []byte(`{"number":42,"pull_request":{"number":42}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_TOKEN", "token")
	t.Setenv("GITHUB_REPOSITORY", "octo/repo")
	t.Setenv("GITHUB_EVENT_PATH", eventPath)
	t.Setenv("GITHUB_SHA", "deadbeef")

	target, err := ResolveTarget("", 0, "")
	if err != nil {
		t.Fatalf("ResolveTarget: %v", err)
	}
	if target.Owner != "octo" || target.Repo != "repo" || target.PR != 42 {
		t.Errorf("target = %+v, want octo/repo PR 42", target)
	}
	if target.Token != "token" || target.CommitSHA != "deadbeef" {
		t.Errorf("target credentials/commit = %+v", target)
	}
}

func TestResolveTargetFlagsBeatEnv(t *testing.T) {
	clearCIEnv(t)
	t.Setenv("GITHUB_TOKEN", "env-token")
	t.Setenv("GITHUB_REPOSITORY", "envowner/envrepo")
	t.Setenv("GITHUB_REF", "refs/pull/8/merge")

	target, err := ResolveTarget("flagowner/flagrepo", 12, "flag-token")
	if err != nil {
		t.Fatalf("ResolveTarget: %v", err)
	}
	if target.Owner != "flagowner" || target.Repo != "flagrepo" || target.PR != 12 || target.Token != "flag-token" {
		t.Errorf("flags did not win: %+v", target)
	}
}

func TestResolveTargetMissingToken(t *testing.T) {
	clearCIEnv(t)
	t.Setenv("GITHUB_REPOSITORY", "octo/repo")
	t.Setenv("GITHUB_REF", "refs/pull/8/merge")
	_, err := ResolveTarget("", 0, "")
	if err == nil || !strings.Contains(err.Error(), "GITHUB_TOKEN") {
		t.Fatalf("missing token error = %v, want clear GITHUB_TOKEN message", err)
	}
}

func TestSplitRepoSlugAcceptsGitHubURLs(t *testing.T) {
	for _, input := range []string{
		"octo/repo",
		"octo/repo.git",
		"https://github.com/octo/repo",
		"https://github.com/octo/repo.git",
		"git@github.com:octo/repo.git",
	} {
		owner, repo, ok := SplitRepoSlug(input)
		if !ok || owner != "octo" || repo != "repo" {
			t.Errorf("SplitRepoSlug(%q) = %q, %q, %v", input, owner, repo, ok)
		}
	}
}

func clearCIEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"GITHUB_TOKEN", "GITHUB_REPOSITORY", "GITHUB_EVENT_PATH", "GITHUB_REF", "GITHUB_SHA",
		"CI_COMMIT_SHA", "GIT_COMMIT", "CI_REPOSITORY", "CI_REPO", "CI_REPOSITORY_SLUG",
		"CI_REPOSITORY_URL", "GIT_URL", "PR_NUMBER", "PULL_REQUEST_NUMBER", "CHANGE_ID",
		"CI_PULL_REQUEST", "ghprbPullId",
	} {
		t.Setenv(key, "")
	}
}
