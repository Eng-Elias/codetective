package gitlab

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Eng-Elias/codetective/internal/diff"
	"github.com/Eng-Elias/codetective/internal/model"
)

const (
	mrPath   = "/api/v4/projects/group/sub/project/merge_requests/1"
	discPath = mrPath + "/discussions"
)

// discussionsServer mocks the MR diff_refs fetch, the discussions list,
// and discussion creation. posted collects each created position.
func discussionsServer(t *testing.T, existing []any, posted *[]map[string]any) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == mrPath:
			writeJSON(w, http.StatusOK, map[string]any{
				"iid": 1,
				"diff_refs": map[string]any{
					"base_sha": "base1", "start_sha": "start1", "head_sha": "head1",
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == discPath:
			writeJSON(w, http.StatusOK, existing)
		case r.Method == http.MethodPost && r.URL.Path == discPath:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			*posted = append(*posted, body)
			writeJSON(w, http.StatusCreated, map[string]any{"id": "disc-1"})
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
}

func inDiffFinding(path string, line int, fp string) model.Finding {
	return model.Finding{
		Path: path, Line: line, Severity: model.SeverityHigh,
		Message: "issue " + fp, Fingerprint: fp,
		RuleIDs: []string{"rule.x"},
	}
}

func TestPublishDiscussionsPositions(t *testing.T) {
	var posted []map[string]any
	server := discussionsServer(t, []any{}, &posted)
	defer server.Close()

	c := newTestClient(t, server.URL)
	diffMap := diff.Map{"app.py": {{Start: 1, End: 10}}}
	findings := []model.Finding{
		inDiffFinding("app.py", 3, "fpv1:one"),
		inDiffFinding("app.py", 50, "fpv1:offdiff"), // outside ranges
		inDiffFinding("other.py", 2, "fpv1:filemissing"),
		{Path: "app.py", Line: 0, Severity: model.SeverityLow, Fingerprint: "fpv1:filelevel"},
	}
	res, err := c.PublishDiscussions(context.Background(), findings, diffMap, "test")
	if err != nil {
		t.Fatalf("PublishDiscussions: %v", err)
	}
	if res.Posted != 1 {
		t.Fatalf("posted = %d, want 1 (only the in-diff finding)", res.Posted)
	}
	if len(posted) != 1 {
		t.Fatalf("expected 1 discussion POST, got %d", len(posted))
	}
	pos, ok := posted[0]["position"].(map[string]any)
	if !ok {
		t.Fatalf("position missing: %v", posted[0])
	}
	checks := map[string]any{
		"position_type": "text",
		"base_sha":      "base1",
		"start_sha":     "start1",
		"head_sha":      "head1",
		"new_path":      "app.py",
		"old_path":      "app.py",
		"new_line":      float64(3),
	}
	for k, want := range checks {
		if pos[k] != want {
			t.Errorf("position[%s] = %v, want %v", k, pos[k], want)
		}
	}
	body, _ := posted[0]["body"].(string)
	if !strings.Contains(body, "fpv1:one") || !strings.Contains(body, "<!-- cd-fp:fpv1:one -->") {
		t.Errorf("discussion body missing fingerprint marker: %q", body)
	}
}

func TestPublishDiscussionsSkipsExistingFingerprints(t *testing.T) {
	var posted []map[string]any
	existing := []any{
		map[string]any{
			"id": "d1",
			"notes": []any{
				map[string]any{"body": "old note <!-- cd-fp:fpv1:dup --> tail", "system": false},
			},
		},
	}
	server := discussionsServer(t, existing, &posted)
	defer server.Close()

	c := newTestClient(t, server.URL)
	diffMap := diff.Map{"app.py": {{Start: 1, End: 10}}}
	findings := []model.Finding{
		inDiffFinding("app.py", 3, "fpv1:dup"),
		inDiffFinding("app.py", 4, "fpv1:new"),
	}
	res, err := c.PublishDiscussions(context.Background(), findings, diffMap, "test")
	if err != nil {
		t.Fatalf("PublishDiscussions: %v", err)
	}
	if res.Posted != 1 {
		t.Fatalf("posted = %d, want 1 (duplicate skipped)", res.Posted)
	}
	if res.Skipped != 1 {
		t.Errorf("skipped = %d, want 1", res.Skipped)
	}
}

func TestPublishDiscussionsNilDiffMap(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("no API calls expected with nil diffMap: %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()

	c := newTestClient(t, server.URL)
	res, err := c.PublishDiscussions(context.Background(), []model.Finding{inDiffFinding("a.go", 1, "fpv1:x")}, nil, "test")
	if err != nil {
		t.Fatalf("PublishDiscussions: %v", err)
	}
	if res.Posted != 0 {
		t.Errorf("posted = %d, want 0", res.Posted)
	}
}

func TestPublishDiscussionsPermissionError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusForbidden, map[string]string{"message": "403"})
	}))
	defer server.Close()

	c := newTestClient(t, server.URL)
	_, err := c.PublishDiscussions(context.Background(),
		[]model.Finding{inDiffFinding("app.py", 3, "fpv1:x")},
		diff.Map{"app.py": {{Start: 1, End: 10}}}, "test")
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestFingerprintFromBody(t *testing.T) {
	cases := map[string]string{
		"note <!-- cd-fp:fpv1:abc --> tail": "fpv1:abc",
		"no marker":                         "",
		"<!-- cd-fp:unterminated":           "",
	}
	for body, want := range cases {
		if got := fingerprintFromBody(body); got != want {
			t.Errorf("fingerprintFromBody(%q) = %q, want %q", body, got, want)
		}
	}
}
