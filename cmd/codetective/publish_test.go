package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Eng-Elias/codetective/internal/config"
	"github.com/Eng-Elias/codetective/internal/diff"
	"github.com/Eng-Elias/codetective/internal/model"
	ghpublish "github.com/Eng-Elias/codetective/internal/publish/github"
)

func TestWriteOutputAndPublishPermissionErrorDegrades(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "Resource not accessible by integration"})
	}))
	defer server.Close()

	cfg := config.Defaults()
	cfg.Report.Output = filepath.Join(t.TempDir(), "report.md")
	opts := &ghpublish.Options{
		Target: ghpublish.Target{
			Owner:     "octo",
			Repo:      "repo",
			PR:        4,
			Token:     "token",
			CommitSHA: "abc123",
		},
		Mode:       "update",
		Version:    "test",
		ScanID:     "scan123",
		APIBaseURL: server.URL,
	}
	if err := writeOutputAndPublish(context.Background(), nil, nil, cfg, outputMeta{RepoRoot: "."}, opts, nil); err != nil {
		t.Fatalf("permission failure should degrade without failing the scan: %v", err)
	}
}

func TestSARIFUploadFailureDoesNotFailScan(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/repo/issues/4/comments":
			_ = json.NewEncoder(w).Encode([]any{})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/octo/repo/issues/4/comments":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 10, "html_url": "https://example.test/comment/10"})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/repo":
			_ = json.NewEncoder(w).Encode(map[string]any{"private": false})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/octo/repo/code-scanning/sarifs":
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "security-events write permission missing"})
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	cfg := config.Defaults()
	cfg.Report.Output = filepath.Join(t.TempDir(), "report.md")
	opts := &ghpublish.Options{
		Target: ghpublish.Target{
			Owner: "octo", Repo: "repo", PR: 4, Token: "token", CommitSHA: "abc123",
		},
		Mode: "update", Version: "test", ScanID: "scan123", APIBaseURL: server.URL,
	}
	if err := writeOutputAndPublish(context.Background(), nil, nil, cfg, outputMeta{RepoRoot: "."}, opts, nil); err != nil {
		t.Fatalf("SARIF upload failure should degrade without failing the scan: %v", err)
	}
}

func TestSuccessfulSARIFUploadSuppressesDuplicateReviewAnnotations(t *testing.T) {
	reviewPosts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/repo/issues/4/comments":
			_ = json.NewEncoder(w).Encode([]any{})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/octo/repo/issues/4/comments":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 10})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/repo":
			_ = json.NewEncoder(w).Encode(map[string]any{"private": false})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/octo/repo/code-scanning/sarifs":
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "upload-1"})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/octo/repo/pulls/4/reviews":
			reviewPosts++
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 11})
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	cfg := config.Defaults()
	cfg.Report.Output = filepath.Join(t.TempDir(), "report.md")
	opts := &ghpublish.Options{
		Target: ghpublish.Target{Owner: "octo", Repo: "repo", PR: 4, Token: "token", CommitSHA: "abc123"},
		Mode:   "update", Version: "test", APIBaseURL: server.URL,
	}
	findings := []model.Finding{{Path: "app.py", Line: 2, Severity: model.SeverityHigh, Message: "in diff"}}
	diffMap := diff.Map{"app.py": {{Start: 1, End: 3}}}
	if err := writeOutputAndPublish(context.Background(), findings, findings, cfg, outputMeta{RepoRoot: "."}, opts, diffMap); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if reviewPosts != 0 {
		t.Fatalf("successful SARIF upload should not be duplicated by review annotations; got %d review posts", reviewPosts)
	}
}

func TestFailedSARIFUploadFallsBackToReviewAnnotations(t *testing.T) {
	reviewPosts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/repo/issues/4/comments":
			_ = json.NewEncoder(w).Encode([]any{})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/octo/repo/issues/4/comments":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 10})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/repo":
			_ = json.NewEncoder(w).Encode(map[string]any{"private": false})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/octo/repo/code-scanning/sarifs":
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "forbidden"})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/octo/repo/pulls/4/reviews":
			reviewPosts++
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 11})
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	cfg := config.Defaults()
	cfg.Report.Output = filepath.Join(t.TempDir(), "report.md")
	opts := &ghpublish.Options{
		Target: ghpublish.Target{Owner: "octo", Repo: "repo", PR: 4, Token: "token", CommitSHA: "abc123"},
		Mode:   "update", Version: "test", APIBaseURL: server.URL,
	}
	findings := []model.Finding{{Path: "app.py", Line: 2, Severity: model.SeverityHigh, Message: "in diff"}}
	diffMap := diff.Map{"app.py": {{Start: 1, End: 3}}}
	if err := writeOutputAndPublish(context.Background(), findings, findings, cfg, outputMeta{RepoRoot: "."}, opts, diffMap); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if reviewPosts != 1 {
		t.Fatalf("failed SARIF upload should fall back to one batched review; got %d posts", reviewPosts)
	}
}
