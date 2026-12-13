package github

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestUploadSARIFEligibilityPaths(t *testing.T) {
	tests := []struct {
		name           string
		private        bool
		advancedStatus string
		wantUpload     bool
		wantSkip       bool
	}{
		{name: "public repository uploads", wantUpload: true},
		{name: "private with advanced security uploads", private: true, advancedStatus: "enabled", wantUpload: true},
		{name: "private without advanced security skips", private: true, wantSkip: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			posts := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/repos/octo/repo":
					repo := map[string]any{"private": tt.private}
					if tt.advancedStatus != "" {
						repo["security_and_analysis"] = map[string]any{
							"advanced_security": map[string]string{"status": tt.advancedStatus},
						}
					}
					_ = json.NewEncoder(w).Encode(repo)
				case "/repos/octo/repo/code-scanning/sarifs":
					posts++
					var body struct {
						CommitSHA string `json:"commit_sha"`
						Ref       string `json:"ref"`
						SARIF     string `json:"sarif"`
						ToolName  string `json:"tool_name"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Fatalf("decode upload body: %v", err)
					}
					if body.CommitSHA != "abc123" || body.Ref != "refs/pull/7/head" || body.ToolName != "codetective" {
						t.Fatalf("unexpected upload metadata: %+v", body)
					}
					compressed, err := base64.StdEncoding.DecodeString(body.SARIF)
					if err != nil {
						t.Fatalf("sarif is not base64: %v", err)
					}
					zr, err := gzip.NewReader(bytes.NewReader(compressed))
					if err != nil {
						t.Fatalf("sarif is not gzip: %v", err)
					}
					plain, err := io.ReadAll(zr)
					if err != nil {
						t.Fatalf("read gzip: %v", err)
					}
					if !bytes.Contains(plain, []byte(`"runs"`)) {
						t.Fatalf("decompressed payload does not look like SARIF: %s", plain)
					}
					w.WriteHeader(http.StatusAccepted)
					_ = json.NewEncoder(w).Encode(map[string]string{"id": "upload-1", "url": "https://example.test/upload-1"})
				default:
					t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
				}
			}))
			defer server.Close()

			result, err := UploadSARIF(context.Background(), []byte(`{"version":"2.1.0","runs":[]}`), SARIFUploadOptions{
				Target: Target{Owner: "octo", Repo: "repo", PR: 7, Token: "token", CommitSHA: "abc123", Ref: "refs/pull/7/merge"},
				Mode:   "auto", Version: "test", APIBaseURL: server.URL,
			})
			if err != nil {
				t.Fatalf("UploadSARIF: %v", err)
			}
			if result.Uploaded != tt.wantUpload || result.Skipped != tt.wantSkip {
				t.Fatalf("unexpected result %+v", result)
			}
			if tt.wantUpload && posts != 1 {
				t.Fatalf("expected one upload POST, got %d", posts)
			}
			if tt.wantSkip && posts != 0 {
				t.Fatalf("ineligible repository should not POST SARIF")
			}
			if tt.wantSkip && result.Reason == "" {
				t.Fatalf("skip should include a one-line reason")
			}
		})
	}
}

func TestUploadSARIFNeverDoesNotCallAPI(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	result, err := UploadSARIF(context.Background(), []byte(`{"runs":[]}`), SARIFUploadOptions{
		Target: Target{Owner: "octo", Repo: "repo", Token: "token", CommitSHA: "abc123"},
		Mode:   "never", APIBaseURL: server.URL,
	})
	if err != nil || !result.Skipped || calls != 0 {
		t.Fatalf("mode never should skip without API calls: result=%+v err=%v calls=%d", result, err, calls)
	}
}

func TestUploadSARIFFailureReturnsError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/repos/octo/repo" {
			_ = json.NewEncoder(w).Encode(map[string]any{"private": false})
			return
		}
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "forbidden"})
	}))
	defer server.Close()
	_, err := UploadSARIF(context.Background(), []byte(`{"runs":[]}`), SARIFUploadOptions{
		Target: Target{Owner: "octo", Repo: "repo", Token: "token", CommitSHA: "abc123", Ref: "refs/heads/main"},
		Mode:   "auto", APIBaseURL: server.URL,
	})
	if err == nil {
		t.Fatalf("expected upload failure")
	}
}
