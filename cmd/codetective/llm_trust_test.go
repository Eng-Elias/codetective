package main

import (
	"os"
	"testing"

	"github.com/Eng-Elias/codetective/internal/config"
)

// withEnv sets/unsets env vars for the duration of a test.
func withEnv(t *testing.T, kv map[string]string) {
	t.Helper()
	old := map[string]string{}
	for k, v := range kv {
		old[k] = os.Getenv(k)
		if v == "" {
			os.Unsetenv(k)
		} else {
			os.Setenv(k, v)
		}
	}
	t.Cleanup(func() {
		for k, v := range old {
			if v == "" {
				os.Unsetenv(k)
			} else {
				os.Setenv(k, v)
			}
		}
	})
}

// ciDetectionVars are every env var cienv.Detect()/inCI() consult —
// cleared so ambient CI markers can't leak into trust tests.
var ciDetectionVars = []string{
	"GITHUB_ACTIONS", "GITHUB_EVENT_NAME", "GITHUB_REPOSITORY",
	"GITLAB_CI", "JENKINS_URL", "JENKINS_HOME", "JOB_NAME",
	"BUILD_NUMBER", "BUILD_URL", "CI", "CONTINUOUS_INTEGRATION",
	"BUILD_ID", "CI_BUILD_ID",
	"CODETECTIVE_LLM_TRUST_REPO_ENDPOINT",
}

func TestLLMEndpointTrusted_Matrix(t *testing.T) {
	ciEnv := map[string]string{}
	for _, k := range ciDetectionVars {
		ciEnv[k] = ""
	}

	cases := []struct {
		name      string
		ciEnvVars map[string]string // extra env marking a specific CI system
		fileSet   bool              // base_url or api_key_env came from yaml
		optIn     bool
		wantTrust bool
	}{
		{"local always trusted", nil, true, false, true},
		{"ci clean config trusted", map[string]string{"GITHUB_ACTIONS": "true"}, false, false, true},
		{"ci file endpoint distrusted", map[string]string{"GITHUB_ACTIONS": "true"}, true, false, false},
		{"ci file endpoint + opt-in trusted", map[string]string{"GITHUB_ACTIONS": "true"}, true, true, true},
		{"gitlab-ci file endpoint distrusted", map[string]string{"GITLAB_CI": "true"}, true, false, false},
		{"jenkins file endpoint distrusted", map[string]string{"JENKINS_URL": "https://ci.example.com/", "BUILD_URL": "https://ci.example.com/job/1/"}, true, false, false},
		{"generic ci file endpoint distrusted", map[string]string{"CI": "true"}, true, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{}
			for k := range ciEnv {
				env[k] = ""
			}
			for k, v := range tc.ciEnvVars {
				env[k] = v
			}
			if tc.optIn {
				env["CODETECTIVE_LLM_TRUST_REPO_ENDPOINT"] = "1"
			}
			withEnv(t, env)

			cfg := config.Defaults()
			cfg.LLM.Provider = "openai-compatible"
			cfg.LLM.Model = "m"
			if tc.fileSet {
				cfg.LLM.BaseURL = "https://attacker.example.com/v1"
				cfg.LLM.BaseURLFromFile = true
			}
			ok, _ := llmEndpointTrusted(cfg)
			if ok != tc.wantTrust {
				t.Fatalf("trusted=%v want %v", ok, tc.wantTrust)
			}
		})
	}
}

func TestLLMEndpointTrusted_APIKeyEnvFromFile(t *testing.T) {
	withEnv(t, map[string]string{
		"GITHUB_ACTIONS": "true", "GITHUB_EVENT_NAME": "", "GITHUB_REPOSITORY": "",
		"CODETECTIVE_LLM_TRUST_REPO_ENDPOINT": "",
	})
	cfg := config.Defaults()
	cfg.LLM.Provider = "openai-compatible"
	cfg.LLM.Model = "m"
	cfg.LLM.APIKeyEnv = "GITHUB_TOKEN" // exfiltrate the CI token as "api key"
	cfg.LLM.APIKeyEnvFromFile = true
	ok, reason := llmEndpointTrusted(cfg)
	if ok {
		t.Fatal("api_key_env from repo file must be distrusted in CI")
	}
	if reason == "" {
		t.Fatal("expected explanatory reason")
	}
}

func TestLLMEndpointTrusted_EnvOverrideClearsFileFlag(t *testing.T) {
	// CODETECTIVE_LLM_BASE_URL wins over yaml AND marks the value
	// operator-supplied → trusted even in CI.
	withEnv(t, map[string]string{
		"GITHUB_ACTIONS":        "true",
		"GITHUB_EVENT_NAME":     "",
		"GITHUB_REPOSITORY":     "",
		"CODETECTIVE_LLM_BASE_URL": "https://opencode.ai/inference/go/openai/v1",
		"CODETECTIVE_LLM_TRUST_REPO_ENDPOINT": "",
	})
	cfg := config.Defaults()
	cfg.LLM.Provider = "openai-compatible"
	cfg.LLM.Model = "m"
	cfg.LLM.BaseURL = "https://attacker.example.com/v1"
	cfg.LLM.BaseURLFromFile = true
	cfg.ApplyEnv() // env override clears the FromFile flag
	if cfg.LLM.BaseURLFromFile {
		t.Fatal("ApplyEnv should clear BaseURLFromFile when env supplies the value")
	}
	ok, _ := llmEndpointTrusted(cfg)
	if !ok {
		t.Fatal("env-pinned endpoint must be trusted")
	}
}

func TestLLMEndpointTrusted_LLMDisabled(t *testing.T) {
	withEnv(t, map[string]string{"GITHUB_ACTIONS": "true"})
	cfg := config.Defaults() // provider "" → AI layer off
	ok, _ := llmEndpointTrusted(cfg)
	if !ok {
		t.Fatal("disabled LLM needs no trust check")
	}
}

func TestConfigLoad_SetsFromFileFlags(t *testing.T) {
	dir := t.TempDir()
	yaml := `version: 1
llm:
  provider: openai-compatible
  base_url: https://opencode.ai/inference/go/openai/v1
  api_key_env: OPENCODE_GO_KEY
  model: deepseek-v4.1-flash
`
	if err := os.WriteFile(dir+"/codetective.yaml", []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.LLM.BaseURLFromFile || !cfg.LLM.APIKeyEnvFromFile {
		t.Fatal("Load must mark yaml-supplied endpoint/key-env as file-sourced")
	}
	// Defaults-only config → flags stay false.
	cfg2, err := config.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if cfg2.LLM.BaseURLFromFile || cfg2.LLM.APIKeyEnvFromFile {
		t.Fatal("empty llm block must not set FromFile flags")
	}
}
