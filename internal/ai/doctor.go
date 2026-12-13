package ai

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// doctorTimeout caps every probe — a hung endpoint should fail fast,
// not eat the full request timeout.
const doctorTimeout = 30 * time.Second

// CheckResult is one doctor check line.
type CheckResult struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
	Hint   string `json:"hint,omitempty"`
}

// DoctorReport is the structured result of `codetective llm doctor`.
type DoctorReport struct {
	Provider  string        `json:"provider"`
	Endpoint  string        `json:"endpoint"`
	Model     string        `json:"model"`
	APIKeyEnv string        `json:"api_key_env,omitempty"` // env var NAME, never the value
	KeySet    bool          `json:"key_set"`
	Checks    []CheckResult `json:"checks"`
	OK        bool          `json:"ok"`
}

// modelLister is implemented by adapters that can enumerate models.
type modelLister interface {
	ListModels(ctx context.Context) ([]string, error)
}

// RunDoctor checks the LLM setup end-to-end: config, credentials,
// reachability, auth, model presence, and a minimal completion. It never
// returns a hard error for check failures — those are data, not crashes.
func RunDoctor(ctx context.Context, s Settings) DoctorReport {
	report := DoctorReport{Provider: s.Provider, Endpoint: s.BaseURL}

	s, err := s.normalize()
	if err != nil {
		report.Checks = append(report.Checks, CheckResult{
			Name: "config", OK: false, Detail: err.Error(),
			Hint: "fix the llm: block in codetective.yaml",
		})
		return report
	}
	report.Provider = s.Provider
	report.Endpoint = s.BaseURL
	report.Model = s.Model
	report.APIKeyEnv = s.keyEnvName()

	// Shorter fuse for diagnostics.
	if s.Timeout > doctorTimeout {
		s.Timeout = doctorTimeout
	}
	key := s.apiKey()
	report.KeySet = key != ""

	provider := buildProvider(s, key)

	add := func(name string, ok bool, detail, hint string) {
		report.Checks = append(report.Checks, CheckResult{Name: name, OK: ok, Detail: detail, Hint: hint})
	}

	// --- credentials (before any network I/O) ---
	switch {
	case !s.NeedsKey():
		add("credentials", true, "no API key required ("+s.Provider+")", "")
	case key != "":
		add("credentials", true, "key resolved from "+report.APIKeyEnv, "")
	default:
		add("credentials", false, "no API key found",
			fmt.Sprintf("set env %s or point llm.api_key_env at the variable holding your key", report.APIKeyEnv))
	}

	// --- endpoint reachability + auth + model list (one probe) ---
	var models []string
	modelsOK := false
	skipRest := "" // reason to skip model/completion checks
	if lister, ok := provider.(modelLister); ok {
		listCtx, cancel := context.WithTimeout(ctx, doctorTimeout)
		models, err = lister.ListModels(listCtx)
		cancel()
		switch {
		case err == nil:
			modelsOK = true
			add("endpoint", true, fmt.Sprintf("reachable (%s); %d model(s) listed", s.BaseURL, len(models)), "")
		default:
			switch KindOf(err) {
			case KindTransport:
				add("endpoint", false, fmt.Sprintf("cannot reach %s: %v", s.BaseURL, err),
					unreachableHint(s.Provider))
				skipRest = "endpoint unreachable"
			case KindAuth:
				// HTTP response received — the endpoint IS reachable;
				// the credentials are what failed.
				add("endpoint", true, fmt.Sprintf("reachable (%s) — auth rejected the probe", s.BaseURL), "")
				add("auth", false, fmt.Sprintf("HTTP %d from models endpoint", statusOf(err)),
					fmt.Sprintf("check the key in env %s — invalid or expired?", report.APIKeyEnv))
				skipRest = "auth failed"
			default:
				add("endpoint", false, fmt.Sprintf("models probe failed: %v", err),
					"check llm.base_url — openai-compatible endpoints usually end in /v1")
				skipRest = "endpoint probe failed"
			}
		}
	} else {
		add("endpoint", true, "reachable (no model-list API)", "")
	}

	// --- model presence ---
	model := s.ModelFor("review") // shared default unless agent override set
	if model == "" && modelsOK && len(models) > 0 {
		model = models[0]
		report.Model = model
	}
	if skipRest != "" {
		add("model", true, "skipped — "+skipRest, "")
	} else if !modelsOK {
		add("model", true, "unverified — endpoint has no model list", "")
	} else if model == "" {
		add("model", false, "no model configured and none listed by endpoint",
			"set llm.model (for ollama: `ollama pull <model>` first)")
	} else if containsStr(models, model) {
		add("model", true, fmt.Sprintf("%q present in endpoint model list", model), "")
	} else {
		add("model", false, fmt.Sprintf("%q not in endpoint model list (%d available)", model, len(models)),
			modelHint(s.Provider, model, models))
	}

	// --- completion smoke test ---
	if skipRest != "" || model == "" {
		add("completion", true, "skipped — cannot attempt", "")
	} else {
		zero := 0.0
		start := time.Now()
		resp, err := provider.Complete(ctx, Request{
			Model:       model,
			Messages:    []Message{{Role: RoleUser, Content: "Reply with exactly: OK"}},
			MaxTokens:   16,
			Temperature: &zero,
		})
		if err != nil {
			add("completion", false, completionErrDetail(err), completionErrHint(err, s.Provider, model))
		} else {
			content := strings.TrimSpace(resp.Content)
			if content == "" && len(resp.ToolCalls) == 0 {
				add("completion", false, "empty response", "model may be misconfigured or the endpoint returned nothing")
			} else {
				add("completion", true, fmt.Sprintf("responded in %s (%d prompt + %d completion tokens)",
					time.Since(start).Round(time.Millisecond), resp.Usage.PromptTokens, resp.Usage.CompletionTokens), "")
			}
		}
	}

	report.OK = true
	for _, c := range report.Checks {
		if !c.OK {
			report.OK = false
			break
		}
	}
	return report
}

func statusOf(err error) int {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.Status
	}
	return 0
}

func containsStr(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func unreachableHint(provider string) string {
	if provider == ProviderOllama {
		return "is Ollama running? try `ollama serve` (default http://localhost:11434)"
	}
	return "is the endpoint reachable? check llm.base_url, VPN/proxy, and that the service is up"
}

func modelHint(provider, model string, models []string) string {
	if provider == ProviderOllama {
		return fmt.Sprintf("pull it first: `ollama pull %s`", model)
	}
	const maxShow = 5
	show := models
	if len(show) > maxShow {
		show = show[:maxShow]
	}
	return fmt.Sprintf("available: %s — fix llm.model or pull/pull the right model", strings.Join(show, ", "))
}

func completionErrDetail(err error) string {
	return fmt.Sprintf("completion call failed: %v", err)
}

func completionErrHint(err error, provider, model string) string {
	var ae *APIError
	if errors.As(err, &ae) {
		switch ae.Kind() {
		case KindAuth:
			return "credentials rejected — check the API key"
		case KindNotFound, KindClient:
			if strings.Contains(strings.ToLower(ae.Message), "model") {
				return fmt.Sprintf("model %q may not exist on this endpoint — check llm.model", model)
			}
		case KindTransport:
			return unreachableHint(provider)
		case KindRateLimit:
			return "rate limited — retry later or raise limits"
		}
	}
	return "inspect the error above; the endpoint accepted the probe but rejected the completion"
}
