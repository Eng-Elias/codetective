package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Eng-Elias/codetective/internal/publish"
)

const testProject = "group/sub/project"

// newTestClient builds a client pointed at server. t carries explicit
// target fields so env resolution inside newClient cannot interfere.
func newTestClient(t *testing.T, serverURL string) *client {
	t.Helper()
	c, err := newClient(publish.Target{
		Repo:      testProject,
		PR:        1,
		Token:     "tok",
		CommitSHA: "abc123",
		Ref:       "feature",
	}, serverURL, "test")
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	return c.(*client)
}

func notesPath(suffix string) string {
	return "/api/v4/projects/group/sub/project/merge_requests/1/notes" + suffix
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func decodeBody(r *http.Request) map[string]any {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	return body
}

func TestStickyCommentCreate(t *testing.T) {
	var createdBody string
	var sawDiffHeadSHA bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == notesPath(""):
			writeJSON(w, http.StatusOK, []any{})
		case r.Method == http.MethodPost && r.URL.Path == notesPath(""):
			form := decodeBody(r)
			createdBody, _ = form["body"].(string)
			sawDiffHeadSHA = form["merge_request_diff_head_sha"] == "abc123"
			writeJSON(w, http.StatusCreated, map[string]any{"id": 42})
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	c := newTestClient(t, server.URL)
	res, err := c.StickyComment(context.Background(), "## report", publish.Options{Mode: "update", Version: "test"})
	if err != nil {
		t.Fatalf("StickyComment: %v", err)
	}
	if res.Action != "created" || res.CommentID != 42 {
		t.Errorf("result = %+v, want created/42", res)
	}
	if !strings.Contains(createdBody, publish.Sentinel) {
		t.Error("created note missing sentinel marker")
	}
	if !sawDiffHeadSHA {
		t.Error("create note did not pin merge_request_diff_head_sha")
	}
}

func TestStickyCommentUpdateExisting(t *testing.T) {
	updated := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == notesPath(""):
			writeJSON(w, http.StatusOK, []any{
				map[string]any{"id": 7, "body": "unrelated"},
				map[string]any{"id": 9, "body": publish.Sentinel + "\nold report"},
			})
		case r.Method == http.MethodPut && r.URL.Path == notesPath("/9"):
			updated = true
			writeJSON(w, http.StatusOK, map[string]any{"id": 9})
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	c := newTestClient(t, server.URL)
	res, err := c.StickyComment(context.Background(), "## report", publish.Options{Mode: "update"})
	if err != nil {
		t.Fatalf("StickyComment: %v", err)
	}
	if res.Action != "updated" || res.CommentID != 9 {
		t.Errorf("result = %+v, want updated/9", res)
	}
	if !updated {
		t.Error("expected PUT to existing note 9")
	}
}

func TestStickyCommentReplaceDeletesOld(t *testing.T) {
	deleted := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == notesPath(""):
			writeJSON(w, http.StatusOK, []any{
				map[string]any{"id": 9, "body": publish.Sentinel + "\nold"},
			})
		case r.Method == http.MethodDelete && r.URL.Path == notesPath("/9"):
			deleted = true
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == notesPath(""):
			writeJSON(w, http.StatusCreated, map[string]any{"id": 11})
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	c := newTestClient(t, server.URL)
	res, err := c.StickyComment(context.Background(), "## report", publish.Options{Mode: "replace"})
	if err != nil {
		t.Fatalf("StickyComment: %v", err)
	}
	if res.Action != "replaced" || res.CommentID != 11 {
		t.Errorf("result = %+v, want replaced/11", res)
	}
	if !deleted {
		t.Error("expected DELETE of old note before create")
	}
}

func TestStickyCommentCreateModeSkipsExisting(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == notesPath("") {
			writeJSON(w, http.StatusOK, []any{
				map[string]any{"id": 9, "body": publish.Sentinel + "\nold"},
			})
			return
		}
		t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()

	c := newTestClient(t, server.URL)
	res, err := c.StickyComment(context.Background(), "## report", publish.Options{Mode: "create"})
	if err != nil {
		t.Fatalf("StickyComment: %v", err)
	}
	if res.Action != "unchanged" || res.CommentID != 9 {
		t.Errorf("result = %+v, want unchanged/9", res)
	}
}

func TestStickyCommentDryRunMakesNoCalls(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("dry-run must not call the API: %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()

	c := newTestClient(t, server.URL)
	res, err := c.StickyComment(context.Background(), "## report", publish.Options{Mode: "update", DryRun: true})
	if err != nil {
		t.Fatalf("StickyComment: %v", err)
	}
	if !res.DryRun || res.Action != "dry-run" {
		t.Errorf("result = %+v, want dry-run", res)
	}
	if !strings.Contains(res.Body, publish.Sentinel) {
		t.Error("dry-run body missing sentinel")
	}
}

func TestStickyCommentPermissionError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusForbidden, map[string]string{"message": "403 Forbidden"})
	}))
	defer server.Close()

	c := newTestClient(t, server.URL)
	_, err := c.StickyComment(context.Background(), "## report", publish.Options{Mode: "update"})
	var permErr *publish.PermissionError
	if !errors.As(err, &permErr) {
		t.Fatalf("expected PermissionError, got %v", err)
	}
}

func TestStatusMapsStates(t *testing.T) {
	var gotState, gotName, gotSHA string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prefix := "/api/v4/projects/group/sub/project/statuses/"
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, prefix) {
			gotSHA = strings.TrimPrefix(r.URL.Path, prefix)
			body := decodeBody(r)
			gotState, _ = body["state"].(string)
			gotName, _ = body["name"].(string)
			writeJSON(w, http.StatusCreated, map[string]any{"id": 1})
			return
		}
		t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()

	c := newTestClient(t, server.URL)
	for in, want := range map[string]string{
		"pending": "pending",
		"success": "success",
		"failure": "failed",
		"error":   "failed",
	} {
		gotState = ""
		if err := c.Status(context.Background(), publish.StatusOptions{
			Name: "codetective/scan", State: in, Description: "desc",
		}); err != nil {
			t.Fatalf("Status(%q): %v", in, err)
		}
		if gotState != want {
			t.Errorf("Status(%q) state = %q, want %q", in, gotState, want)
		}
	}
	if gotSHA != "abc123" {
		t.Errorf("status posted to sha %q, want abc123", gotSHA)
	}
	if gotName != "codetective/scan" {
		t.Errorf("status name = %q", gotName)
	}
}

func TestStatusRequiresSHA(t *testing.T) {
	c := newTestClient(t, "http://127.0.0.1:1")
	c.target.CommitSHA = ""
	err := c.Status(context.Background(), publish.StatusOptions{State: "success"})
	if err == nil || !strings.Contains(err.Error(), "SHA") {
		t.Fatalf("expected SHA error, got %v", err)
	}
}

func TestCapabilities(t *testing.T) {
	c := newTestClient(t, "http://127.0.0.1:1")
	caps := c.Capabilities()
	if caps.SARIFUpload {
		t.Error("gitlab must not claim SARIF capability")
	}
	if !caps.Annotations || !caps.CommitState {
		t.Error("gitlab must claim annotations + commit-state capabilities")
	}
}

func TestProjectIDPathEscaped(t *testing.T) {
	// The project path must reach the API as a single escaped segment.
	var sawPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawPath = r.URL.EscapedPath()
		writeJSON(w, http.StatusOK, []any{})
	}))
	defer server.Close()

	c := newTestClient(t, server.URL)
	if _, err := c.findStickyNote(context.Background()); err != nil {
		t.Fatalf("findStickyNote: %v", err)
	}
	if !strings.Contains(sawPath, "group%2Fsub%2Fproject") {
		t.Errorf("project id not path-escaped on the wire: %s", sawPath)
	}
}
