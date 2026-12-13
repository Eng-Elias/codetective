package github

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPublishStatusCreatesCommitStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/repos/octo/repo/statuses/abc123" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		var body struct {
			State       string `json:"state"`
			Context     string `json:"context"`
			Description string `json:"description"`
			TargetURL   string `json:"target_url"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode status: %v", err)
		}
		if body.State != "failure" || body.Context != "codetective" || body.Description == "" || body.TargetURL != "https://example.test/run/1" {
			t.Fatalf("unexpected status body: %+v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 1})
	}))
	defer server.Close()

	err := PublishStatus(context.Background(), StatusOptions{
		Target:      Target{Owner: "octo", Repo: "repo", Token: "token", CommitSHA: "abc123"},
		Name:        "codetective",
		State:       "failure",
		Description: "1 finding(s) at or above fail_on=high",
		TargetURL:   "https://example.test/run/1",
		APIBaseURL:  server.URL,
	})
	if err != nil {
		t.Fatalf("PublishStatus: %v", err)
	}
}

func TestPublishStatusRejectsInvalidState(t *testing.T) {
	if err := PublishStatus(context.Background(), StatusOptions{
		Target: Target{Owner: "octo", Repo: "repo", Token: "token", CommitSHA: "abc123"},
		Name:   "codetective", State: "green",
	}); err == nil {
		t.Fatalf("expected invalid state error")
	}
}
