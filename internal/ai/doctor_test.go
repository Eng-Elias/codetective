package ai

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// doctorOpenAIServer serves /v1/models + /v1/chat/completions.
func doctorOpenAIServer(t *testing.T, models []string, chatStatus int) *httptest.Server {
	t.Helper()
	data := make([]map[string]any, 0, len(models))
	for _, m := range models {
		data = append(data, map[string]any{"id": m})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			writeJSON(w, 200, map[string]any{"data": data})
		case "/v1/chat/completions":
			if chatStatus != 200 {
				writeJSON(w, chatStatus, map[string]any{"error": map[string]any{"message": "chat failed"}})
				return
			}
			writeJSON(w, 200, cannedOpenAIResponse())
		default:
			writeJSON(w, 404, map[string]any{"error": "not found"})
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func checkByName(r DoctorReport, name string) *CheckResult {
	for i := range r.Checks {
		if r.Checks[i].Name == name {
			return &r.Checks[i]
		}
	}
	return nil
}

func TestDoctorHappyPathOpenAI(t *testing.T) {
	srv := doctorOpenAIServer(t, []string{"gpt-5-mini", "gpt-5"}, 200)
	report := RunDoctor(context.Background(), Settings{
		Provider: ProviderOpenAICompat,
		BaseURL:  srv.URL + "/v1",
		Model:    "gpt-5-mini",
		APIKey:   "test-key",
		Timeout:  5 * time.Second,
	})
	if !report.OK {
		t.Fatalf("report not OK: %+v", report.Checks)
	}
	for _, name := range []string{"credentials", "endpoint", "model", "completion"} {
		c := checkByName(report, name)
		if c == nil || !c.OK {
			t.Errorf("check %s missing/failed: %+v", name, c)
		}
	}
	if report.Model != "gpt-5-mini" {
		t.Errorf("model = %q", report.Model)
	}
	if report.APIKeyEnv != "OPENAI_API_KEY" {
		t.Errorf("api key env = %q", report.APIKeyEnv)
	}
	// key value must never appear in the report
	if strings.Contains(fmt.Sprintf("%+v", report), "test-key") {
		t.Error("report leaked API key")
	}
}

func TestDoctorUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close() // refuse connections

	report := RunDoctor(context.Background(), Settings{
		Provider: ProviderOllama,
		BaseURL:  url + "/v1",
		Timeout:  2 * time.Second,
	})
	if report.OK {
		t.Fatal("report should fail")
	}
	ep := checkByName(report, "endpoint")
	if ep == nil || ep.OK {
		t.Fatalf("endpoint check = %+v", ep)
	}
	if !strings.Contains(ep.Hint, "ollama serve") {
		t.Errorf("hint = %q, want ollama guidance", ep.Hint)
	}
	// downstream checks skipped, not failed
	for _, name := range []string{"model", "completion"} {
		if c := checkByName(report, name); c == nil || !c.OK {
			t.Errorf("check %s should be skipped-ok: %+v", name, c)
		}
	}
}

func TestDoctorAuthFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 401, map[string]any{"error": map[string]any{"message": "invalid x-api-key"}})
	}))
	t.Cleanup(srv.Close)

	report := RunDoctor(context.Background(), Settings{
		Provider: ProviderAnthropicCompat,
		BaseURL:  srv.URL,
		Model:    "claude-sonnet-4-5",
		APIKey:   "bad-key",
		Timeout:  5 * time.Second,
	})
	if report.OK {
		t.Fatal("report should fail on auth")
	}
	auth := checkByName(report, "auth")
	if auth == nil || auth.OK {
		t.Fatalf("auth check = %+v", auth)
	}
	ep := checkByName(report, "endpoint")
	if ep == nil || !ep.OK {
		t.Errorf("endpoint should be OK (reachable) on 401: %+v", ep)
	}
}

func TestDoctorModelMissing(t *testing.T) {
	// Endpoint lists models but not the configured one; chat still works
	// so ONLY the model check fails.
	srv := doctorOpenAIServer(t, []string{"real-model-a", "real-model-b"}, 200)
	report := RunDoctor(context.Background(), Settings{
		Provider: ProviderOpenAICompat,
		BaseURL:  srv.URL + "/v1",
		Model:    "ghost-model",
		APIKey:   "k",
		Timeout:  5 * time.Second,
	})
	if report.OK {
		t.Fatal("report should fail on missing model")
	}
	m := checkByName(report, "model")
	if m == nil || m.OK {
		t.Fatalf("model check = %+v", m)
	}
	if !strings.Contains(m.Detail, "ghost-model") {
		t.Errorf("detail = %q", m.Detail)
	}
	// completion still attempted and passed — model list isn't authoritative
	if c := checkByName(report, "completion"); c == nil || !c.OK {
		t.Errorf("completion = %+v", c)
	}
}

func TestDoctorNotConfigured(t *testing.T) {
	report := RunDoctor(context.Background(), Settings{})
	if report.OK {
		t.Fatal("empty provider should fail")
	}
	c := checkByName(report, "config")
	if c == nil || c.OK {
		t.Fatalf("config check = %+v", c)
	}
}

func TestDoctorOllamaHappyPath(t *testing.T) {
	// Ollama via /v1 OpenAI-compat surface.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			writeJSON(w, 200, map[string]any{"data": []map[string]any{{"id": "qwen3-coder:30b"}}})
		case "/v1/chat/completions":
			writeJSON(w, 200, cannedOpenAIResponse())
		default:
			writeJSON(w, 404, map[string]any{"error": "nf"})
		}
	}))
	t.Cleanup(srv.Close)

	report := RunDoctor(context.Background(), Settings{
		Provider: ProviderOllama,
		BaseURL:  srv.URL + "/v1",
		Model:    "qwen3-coder:30b",
		Timeout:  5 * time.Second,
	})
	if !report.OK {
		t.Fatalf("ollama doctor failed: %+v", report.Checks)
	}
	cred := checkByName(report, "credentials")
	if cred == nil || !strings.Contains(cred.Detail, "no API key required") {
		t.Errorf("credentials = %+v", cred)
	}
}

func TestDoctorAutoPicksModelWhenUnset(t *testing.T) {
	srv := doctorOpenAIServer(t, []string{"only-model"}, 200)
	report := RunDoctor(context.Background(), Settings{
		Provider: ProviderOpenAICompat,
		BaseURL:  srv.URL + "/v1",
		APIKey:   "k",
		Timeout:  5 * time.Second,
	})
	if !report.OK {
		t.Fatalf("report failed: %+v", report.Checks)
	}
	if report.Model != "only-model" {
		t.Errorf("auto-picked model = %q", report.Model)
	}
}
