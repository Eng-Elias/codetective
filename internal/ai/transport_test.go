package ai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRetryOn429ThenSuccess(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) == 1 {
			w.Header().Set("Retry-After", "0")
			writeJSON(w, 429, map[string]any{"error": map[string]any{"message": "slow down"}})
			return
		}
		writeJSON(w, 200, cannedOpenAIResponse())
	}))
	t.Cleanup(srv.Close)

	tr := newTransport("test", 5*time.Second, 2)
	var out map[string]any
	err := tr.doJSON(context.Background(), http.MethodGet, srv.URL+"/x", nil, nil, &out)
	if err != nil {
		t.Fatalf("doJSON: %v", err)
	}
	if calls != 2 {
		t.Errorf("calls = %d, want 2 (1 retry)", calls)
	}
}

func TestNoRetryOn400(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		writeJSON(w, 400, map[string]any{"error": map[string]any{"message": "bad request"}})
	}))
	t.Cleanup(srv.Close)

	tr := newTransport("test", 5*time.Second, 3)
	err := tr.doJSON(context.Background(), http.MethodGet, srv.URL+"/x", nil, nil, nil)
	var ae *APIError
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v, want *APIError", err)
	}
	if ae.Kind() != KindClient {
		t.Errorf("kind = %v, want KindClient", ae.Kind())
	}
	if calls != 1 {
		t.Errorf("calls = %d, want 1 (4xx never retried)", calls)
	}
}

func TestRetryExhaustionOn500(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		writeJSON(w, 500, map[string]any{"error": "boom"})
	}))
	t.Cleanup(srv.Close)

	tr := newTransport("test", 5*time.Second, 2) // 1 + 2 retries = 3 attempts
	err := tr.doJSON(context.Background(), http.MethodGet, srv.URL+"/x", nil, nil, nil)
	var ae *APIError
	if !errors.As(err, &ae) || ae.Kind() != KindServer {
		t.Fatalf("err = %v, want KindServer", err)
	}
	if calls != 3 {
		t.Errorf("calls = %d, want 3", calls)
	}
}

func TestTransportErrorIsRetryable(t *testing.T) {
	// Connection refused — no server listening.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close() // now refused

	tr := newTransport("test", 2*time.Second, 1)
	start := time.Now()
	err := tr.doJSON(context.Background(), http.MethodGet, url+"/x", nil, nil, nil)
	var ae *APIError
	if !errors.As(err, &ae) || ae.Kind() != KindTransport {
		t.Fatalf("err = %v, want KindTransport", err)
	}
	if ae.Status != 0 {
		t.Errorf("status = %d, want 0", ae.Status)
	}
	// 2 attempts with ~500ms backoff
	if elapsed := time.Since(start); elapsed < 400*time.Millisecond {
		t.Errorf("retried too fast: %v", elapsed)
	}
}

func TestContextCancelAbortsRetry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 500, map[string]any{"error": "boom"})
	}))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already cancelled
	tr := newTransport("test", 5*time.Second, 3)
	err := tr.doJSON(ctx, http.MethodGet, srv.URL+"/x", nil, nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestTimeoutSurfacesAsTransport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		writeJSON(w, 200, map[string]any{"ok": true})
	}))
	t.Cleanup(srv.Close)

	tr := newTransport("test", 50*time.Millisecond, 0)
	err := tr.doJSON(context.Background(), http.MethodGet, srv.URL+"/x", nil, nil, nil)
	var ae *APIError
	if !errors.As(err, &ae) || ae.Kind() != KindTransport {
		t.Fatalf("err = %v, want KindTransport (timeout)", err)
	}
}

func TestErrorKindClassification(t *testing.T) {
	cases := []struct {
		status int
		want   Kind
	}{
		{401, KindAuth}, {403, KindAuth},
		{429, KindRateLimit},
		{404, KindNotFound},
		{400, KindClient}, {422, KindClient},
		{500, KindServer}, {503, KindServer},
	}
	for _, c := range cases {
		ae := &APIError{Status: c.status}
		if ae.Kind() != c.want {
			t.Errorf("status %d → %v, want %v", c.status, ae.Kind(), c.want)
		}
	}
}

func TestRetryAfterParsing(t *testing.T) {
	if d := parseRetryAfter("5"); d != 5*time.Second {
		t.Errorf("parseRetryAfter(5) = %v", d)
	}
	if d := parseRetryAfter(""); d != 0 {
		t.Errorf("empty = %v", d)
	}
	if d := parseRetryAfter("Wed, 21 Oct 2015 07:28:00 GMT"); d != 0 {
		t.Errorf("http-date should be ignored, got %v", d)
	}
	// retryDelay prefers server hint
	ae := &APIError{RetryAfter: 3 * time.Second}
	if d := retryDelay(0, ae); d != 3*time.Second {
		t.Errorf("retryDelay with Retry-After = %v", d)
	}
	// exponential without hint: 500ms, 1s, 2s ...
	for i, want := range []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second} {
		if d := retryDelay(i, nil); d != want {
			t.Errorf("retryDelay(%d) = %v, want %v", i, d, want)
		}
	}
}

func TestErrorMessageExtraction(t *testing.T) {
	cases := []struct {
		body string
		want string
	}{
		{`{"error":{"message":"rate limited"}}`, "rate limited"},
		{`{"error":"plain error"}`, "plain error"},
		{`{"message":"top level"}`, "top level"},
		{`not json at all`, "not json at all"},
	}
	for _, c := range cases {
		if got := extractErrorMessage([]byte(c.body)); got != c.want {
			t.Errorf("extractErrorMessage(%s) = %q, want %q", c.body, got, c.want)
		}
	}
}

func TestSecretRedactionInErrors(t *testing.T) {
	key := "sk-ant-api03-abcdefghijklmnop"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 401, map[string]any{"error": map[string]any{
			"message": "invalid key sk-ant-api03-abcdefghijklmnop provided",
		}})
	}))
	t.Cleanup(srv.Close)

	tr := newTransport("test", 5*time.Second, 0, key)
	err := tr.doJSON(context.Background(), http.MethodGet, srv.URL+"/x", nil, nil, nil)
	if err == nil {
		t.Fatal("expected error")
	}
	// the explicit secret and the sk- pattern must both be gone
	for _, bad := range []string{key, "sk-ant-api03-abcdefghijklmnop"} {
		if strings.Contains(err.Error(), bad) {
			t.Errorf("error leaked secret: %s", err)
		}
	}
}
