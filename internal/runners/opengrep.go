package runners

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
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
	binPath string
	version string
}

func NewOpengrep() Runner {
	return &opengrepRunner{}
}

func (r *opengrepRunner) Name() string { return "opengrep" }
func (r *opengrepRunner) Version() string {
	r.resolve()
	return r.version
}

// Detect: opengrep applies to every repo — it is the primary rule engine.
func (r *opengrepRunner) Detect(repoRoot string) (bool, string) {
	return true, "primary rule engine"
}

// resolve locates the opengrep binary:
// PATH → bundled next to our executable → downloaded cache (~/.cache/codetective/bin).
// Download happens lazily in Run, not here, so list/inspect stays offline.
func (r *opengrepRunner) resolve() string {
	if r.binPath != "" {
		return r.binPath
	}
	// 1. PATH
	if p, err := exec.LookPath("opengrep"); err == nil {
		return r.setBin(p)
	}
	// 2. bundled next to the codetective binary (release packaging)
	if exe, err := os.Executable(); err == nil {
		for _, p := range []string{
			filepath.Join(filepath.Dir(exe), "opengrep"),
			filepath.Join(filepath.Dir(exe), "bin", "opengrep"),
		} {
			if isExecutable(p) {
				return r.setBin(p)
			}
		}
	}
	// 3. previously downloaded cache
	if p := cachedBin(); isExecutable(p) {
		return r.setBin(p)
	}
	// 4. dev convenience: repo-local .codetective/bin (gitignored)
	if wd, err := os.Getwd(); err == nil {
		p := filepath.Join(wd, ".codetective", "bin", "opengrep")
		if isExecutable(p) {
			return r.setBin(p)
		}
	}
	return ""
}

func (r *opengrepRunner) setBin(p string) string {
	r.binPath = p
	out, err := exec.Command(p, "--version").Output()
	if err == nil {
		r.version = strings.TrimSpace(string(out))
	}
	return p
}

func isExecutable(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Mode()&0o111 != 0
}

func cachedBin() string {
	cache, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(cache, "codetective", "bin", "opengrep")
}

// Download fetches the pinned opengrep binary into the user cache.
// We ship it unmodified (LGPL): attribution lives in packaging/NOTICES.
func (r *opengrepRunner) Download(ctx context.Context) error {
	if p := r.resolve(); p != "" {
		return nil
	}
	asset := opengrepAsset()
	if asset == "" {
		return fmt.Errorf("opengrep: no prebuilt binary for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	url := fmt.Sprintf("https://github.com/opengrep/opengrep/releases/download/%s/%s", OpengrepPinnedVersion, asset)
	dest := cachedBin()
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("opengrep download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("opengrep download: HTTP %d from %s", resp.StatusCode, url)
	}
	tmp := dest + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	f.Close()
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	r.setBin(dest)
	return nil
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

func (r *opengrepRunner) Run(ctx context.Context, opts RunOpts) (string, error) {
	bin := r.resolve()
	if bin == "" {
		// lazy download of the pinned release
		if err := r.Download(ctx); err != nil {
			return "", fmt.Errorf("%w: opengrep not found on PATH, not bundled, download failed: %v", ErrUnavailable, err)
		}
		bin = r.binPath
	}

	if opts.RulesDir == "" {
		return "", fmt.Errorf("opengrep: RulesDir required — never run with registry configs")
	}
	if _, err := os.Stat(opts.RulesDir); err != nil {
		return "", fmt.Errorf("opengrep: rules dir %s: %w", opts.RulesDir, err)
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
	args := []string{
		"scan",
		"--config", opts.RulesDir, // ONLY our rules dir — never --config=auto / registry
		"--sarif-output", sarifPath,
		"--quiet",
	}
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
