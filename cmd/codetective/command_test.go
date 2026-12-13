package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runCmdJSON(t *testing.T, o commandOpts) commandResult {
	t.Helper()
	// runCommand prints JSON to stdout; capture via pipe is overkill —
	// test the decision logic by calling the pieces directly instead.
	_ = o
	return commandResult{}
}

func TestCommandParseDispatch(t *testing.T) {
	// Drive runCommand end-to-end with --dry-run (no posting) and capture
	// stdout by swapping os.Stdout.
	cases := []struct {
		name       string
		body       string
		wantAction string
		wantReply  string // substring; "" = none expected
	}{
		{"no mention", "lgtm!", "none", ""},
		{"help", "@codetective help", "reply", "codetective commands"},
		{"malformed", "@codetective ignore", "reply", "needs a finding fingerprint"},
		{"unknown", "@codetective frobnicate", "reply", "unknown command"},
		{"review", "@codetective review", "scan", "queued a fresh review"},
		{"summary", "@codetective summary", "scan", "queued a fresh summary"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := executeCommand(t, commandOpts{body: tc.body, dryRun: true})
			if res.Action != tc.wantAction {
				t.Fatalf("action = %q, want %q (res=%+v)", res.Action, tc.wantAction, res)
			}
			if tc.wantReply != "" && !strings.Contains(res.Reply, tc.wantReply) {
				t.Fatalf("reply missing %q:\n%s", tc.wantReply, res.Reply)
			}
			if res.Posted {
				t.Error("dry-run must not post")
			}
		})
	}
}

func TestCommandIgnoreBaseline(t *testing.T) {
	dir := t.TempDir()
	baselinePath := filepath.Join(dir, "codetective-baseline.json")
	cfgDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(cfgDir, "codetective.yaml"), []byte("version: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res := executeCommand(t, commandOpts{
		body:      "@codetective ignore fpv1:0123456789abcdef",
		baseline:  baselinePath,
		configDir: cfgDir,
		sha:       "abc123",
		dryRun:    true,
	})
	if res.Action != "reply" || !strings.Contains(res.Reply, "ignored") {
		t.Fatalf("unexpected result: %+v", res)
	}
	raw, err := os.ReadFile(baselinePath)
	if err != nil {
		t.Fatalf("baseline not written: %v", err)
	}
	if !strings.Contains(string(raw), "fpv1:0123456789abcdef") {
		t.Fatalf("baseline missing fingerprint:\n%s", raw)
	}
	if !strings.Contains(string(raw), `"ignored": true`) {
		t.Fatalf("baseline entry not marked ignored:\n%s", raw)
	}
}

func TestCommandIgnoreNoBaseline(t *testing.T) {
	t.Setenv("CODETECTIVE_BASELINE", "")
	res := executeCommand(t, commandOpts{
		body:   "@codetective ignore fpv1:0123456789abcdef",
		dryRun: true,
	})
	if !strings.Contains(res.Reply, "no baseline configured") {
		t.Fatalf("expected baseline guidance, got: %s", res.Reply)
	}
}

func TestCommandConfiguration(t *testing.T) {
	cfgDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(cfgDir, "codetective.yaml"), []byte(`version: 1
profile: strict
path_instructions:
  - path: "docs/**"
    skip: true
`), 0o644); err != nil {
		t.Fatal(err)
	}
	res := executeCommand(t, commandOpts{
		body:      "@codetective configuration",
		configDir: cfgDir,
		dryRun:    true,
	})
	for _, want := range []string{"profile: strict", "docs/**", "skip"} {
		if !strings.Contains(res.Reply, want) {
			t.Errorf("configuration reply missing %q:\n%s", want, res.Reply)
		}
	}
}

// executeCommand runs runCommand with stdout captured and returns the
// parsed JSON result.
func executeCommand(t *testing.T, o commandOpts) commandResult {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old }()

	done := make(chan string, 1)
	go func() {
		buf := make([]byte, 0, 4096)
		tmp := make([]byte, 1024)
		for {
			n, rerr := r.Read(tmp)
			if n > 0 {
				buf = append(buf, tmp[:n]...)
			}
			if rerr != nil {
				break
			}
		}
		done <- string(buf)
	}()

	if err := runCommand(o); err != nil {
		t.Fatalf("runCommand: %v", err)
	}
	w.Close()
	os.Stdout = old
	out := <-done

	var res commandResult
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &res); err != nil {
		t.Fatalf("stdout not JSON (%q): %v", out, err)
	}
	return res
}
