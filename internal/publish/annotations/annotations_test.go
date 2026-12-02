package annotations

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Eng-Elias/codetective/internal/diff"
	"github.com/Eng-Elias/codetective/internal/model"
	ghpublish "github.com/Eng-Elias/codetective/internal/publish/github"
)

func TestPublishReviewBatchesOnlyInDiffPositions(t *testing.T) {
	posts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/octo/repo/pulls/7/reviews" || r.Method != http.MethodPost {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		posts++
		var body struct {
			CommitID string `json:"commit_id"`
			Event    string `json:"event"`
			Comments []struct {
				Path string `json:"path"`
				Line int    `json:"line"`
				Side string `json:"side"`
				Body string `json:"body"`
			} `json:"comments"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode review: %v", err)
		}
		if body.CommitID != "headsha" || body.Event != "COMMENT" {
			t.Fatalf("unexpected review metadata: %+v", body)
		}
		if len(body.Comments) != 2 {
			t.Fatalf("expected 2 in-diff comments in one batch, got %+v", body.Comments)
		}
		for i, want := range []int{2, 12} {
			got := body.Comments[i]
			if got.Path != "src/app.py" || got.Line != want || got.Side != "RIGHT" {
				t.Fatalf("comment %d uses wrong coordinates: %+v", i, got)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 99, "html_url": "https://example.test/review/99"})
	}))
	defer server.Close()

	diffMap := diff.Map{"src/app.py": {{Start: 2, End: 3}, {Start: 10, End: 12}}}
	findings := []model.Finding{
		{Path: "src/app.py", Line: 2, Severity: model.SeverityHigh, Message: "first"},
		{Path: "src/app.py", Line: 12, Severity: model.SeverityMedium, Message: "second hunk"},
		{Path: "src/app.py", Line: 8, Severity: model.SeverityHigh, Message: "between hunks"},
		{Path: "src/other.py", Line: 2, Severity: model.SeverityHigh, Message: "other file"},
	}
	result, err := PublishReview(context.Background(), findings, diffMap, Options{
		Target:     ghpublish.Target{Owner: "octo", Repo: "repo", PR: 7, Token: "token", CommitSHA: "headsha"},
		APIBaseURL: server.URL,
	})
	if err != nil {
		t.Fatalf("PublishReview: %v", err)
	}
	if posts != 1 {
		t.Fatalf("expected exactly one review API call, got %d", posts)
	}
	if result.Posted != 2 || result.Skipped != 2 || result.ReviewID != 99 {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestPublishReviewHonorsCommentCap(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Comments []map[string]any `json:"comments"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if len(body.Comments) != 1 {
			t.Fatalf("expected cap of one comment, got %d", len(body.Comments))
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 1})
	}))
	defer server.Close()
	diffMap := diff.Map{"a.py": {{Start: 1, End: 10}}}
	findings := []model.Finding{
		{Path: "a.py", Line: 1, Severity: model.SeverityHigh, Message: "one"},
		{Path: "a.py", Line: 2, Severity: model.SeverityHigh, Message: "two"},
	}
	result, err := PublishReview(context.Background(), findings, diffMap, Options{
		Target: ghpublish.Target{Owner: "octo", Repo: "repo", PR: 7, Token: "token"}, APIBaseURL: server.URL, MaxComments: 1,
	})
	if err != nil {
		t.Fatalf("PublishReview: %v", err)
	}
	if result.Posted != 1 || result.Skipped != 1 {
		t.Fatalf("unexpected cap result: %+v", result)
	}
}

func TestPublishReviewNoValidPositionsDoesNotCallAPI(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	diffMap := diff.Map{"a.py": {{Start: 1, End: 2}}}
	result, err := PublishReview(context.Background(), []model.Finding{{Path: "a.py", Line: 9}}, diffMap, Options{
		Target: ghpublish.Target{Owner: "octo", Repo: "repo", PR: 7, Token: "token"}, APIBaseURL: server.URL,
	})
	if err != nil {
		t.Fatalf("PublishReview: %v", err)
	}
	if calls != 0 || result.Posted != 0 || result.Skipped != 1 {
		t.Fatalf("invalid positions should stay in summary without API call: calls=%d result=%+v", calls, result)
	}
}
