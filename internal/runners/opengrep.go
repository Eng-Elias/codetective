package runners

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Pinned opengrep release — keep in sync with packaging/tools.lock.
const OpengrepPinnedVersion = "v2.1.0"

func init() { register(NewOpengrep()) }

type opengrepRunner struct {
	res *binResolver
}

func NewOpengrep() Runner {
	return &opengrepRunner{res: newBinResolver(ToolDesc{
		Name:          "opengrep",
		PinnedVersion: OpengrepPinnedVersion,
		URL: func() string {
			asset := opengrepAsset()
			if asset == "" {
				return ""
			}
			return fmt.Sprintf("https://github.com/opengrep/opengrep/releases/download/%s/%s", OpengrepPinnedVersion, asset)
		},
		VersionArgs: []string{"--version"},
	})}
}

func opengrepAsset() string {
	switch runtime.GOOS {
	case "linux":
		if runtime.GOARCH == "amd64" {
			return "opengrep_linux_x86"
		}
		if runtime.GOARCH == "arm64" {
			return "opengrep_linux_aarch64"
		}
	case "darwin":
		if runtime.GOARCH == "amd64" {
			return "opengrep_osx_x86"
		}
		if runtime.GOARCH == "arm64" {
			return "opengrep_osx_arm64"
		}
	}
	// windows zip not handled yet — extraction needed
	return ""
}

func (r *opengrepRunner) install(ctx context.Context) error { return r.res.download(ctx) }

func (r *opengrepRunner) Name() string    { return "opengrep" }
func (r *opengrepRunner) Version() string { r.res.path(); return r.res.version }

// Detect: opengrep applies to every repo — it is the primary rule engine.
func (r *opengrepRunner) Detect(repoRoot string) (bool, string) {
	return true, "primary rule engine"
}

func (r *opengrepRunner) Run(ctx context.Context, opts RunOpts) (string, error) {
	bin := r.res.path()
	if bin == "" {
		if err := r.res.download(ctx); err != nil {
			return "", fmt.Errorf("%w: opengrep not found on PATH, not bundled, download failed: %v", ErrUnavailable, err)
		}
		bin = r.res.binPath
	}

	if len(opts.RulesDirs) == 0 {
		return "", fmt.Errorf("opengrep: RulesDirs required — never run with registry configs")
	}
	for _, dir := range opts.RulesDirs {
		if _, err := os.Stat(dir); err != nil {
			return "", fmt.Errorf("opengrep: rules dir %s: %w", dir, err)
		}
	}

	outDir := opts.OutDir
	if outDir == "" {
		var err error
		outDir, err = os.MkdirTemp("", "codetective-opengrep-")
		if err != nil {
			return "", err
		}
	} else if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", err
	}
	sarifPath := filepath.Join(outDir, "opengrep.sarif")

	timeout := time.Duration(opts.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	targets := opts.ChangedFiles
	if len(targets) == 0 {
		targets = []string{opts.RepoRoot}
	}
	args := []string{"scan"}
	for _, dir := range opts.RulesDirs {
		// ONLY our rules dirs — never --config=auto / registry
		args = append(args, "--config", dir)
	}
	args = append(args, "--sarif-output", sarifPath, "--quiet")
	args = append(args, opts.ExtraArgs...)
	args = append(args, targets...)

	cmd := exec.CommandContext(rctx, bin, args...)
	cmd.Dir = opts.RepoRoot
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	if rctx.Err() == context.DeadlineExceeded {
		return "", fmt.Errorf("opengrep: timed out after %s", timeout)
	}
	// opengrep exits non-zero when findings exist — treat as success if SARIF was written
	if _, err := os.Stat(sarifPath); err == nil {
		return sarifPath, nil
	}
	if runErr != nil {
		return "", fmt.Errorf("opengrep: %v: %s", runErr, tail(stderr.String(), 20))
	}
	return "", fmt.Errorf("opengrep: no SARIF output: %s", tail(stderr.String(), 20))
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
