package runners

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// Pinned trivy release — keep in sync with packaging/tools.lock.
const TrivyPinnedVersion = "v0.76.2"

func init() { register(NewTrivy()) }

type trivyRunner struct {
	res *binResolver
}

func NewTrivy() Runner {
	return &trivyRunner{res: newBinResolver(ToolDesc{
		Name:          "trivy",
		PinnedVersion: TrivyPinnedVersion,
		URL: func() string {
			asset := trivyAsset()
			if asset == "" {
				return ""
			}
			return fmt.Sprintf("https://github.com/aquasecurity/trivy/releases/download/%s/%s", TrivyPinnedVersion, asset)
		},
		ArchiveMember: "trivy",
		VersionArgs:   []string{"--version"},
	})}
}

func trivyAsset() string {
	v := TrivyPinnedVersion[1:] // strip leading v — asset names use bare version
	if runtime.GOOS == "linux" {
		switch runtime.GOARCH {
		case "amd64":
			return fmt.Sprintf("trivy_%s_Linux-64bit.tar.gz", v)
		case "arm64":
			return fmt.Sprintf("trivy_%s_Linux-ARM64.tar.gz", v)
		}
	}
	if runtime.GOOS == "darwin" {
		if runtime.GOARCH == "arm64" {
			return fmt.Sprintf("trivy_%s_macOS-ARM64.tar.gz", v)
		}
		return fmt.Sprintf("trivy_%s_macOS-64bit.tar.gz", v)
	}
	return ""
}

func (r *trivyRunner) install(ctx context.Context) error { return r.res.download(ctx) }

func (r *trivyRunner) Name() string    { return "trivy" }
func (r *trivyRunner) Version() string { r.res.path(); return r.res.version }

// Detect: trivy covers deps vulns, IaC misconfigs, secrets — applies everywhere.
func (r *trivyRunner) Detect(repoRoot string) (bool, string) {
	return true, "vuln+misconfig+secret scanner"
}

func (r *trivyRunner) Run(ctx context.Context, opts RunOpts) (string, error) {
	bin := r.res.path()
	if bin == "" {
		if err := r.res.download(ctx); err != nil {
			return "", fmt.Errorf("%w: trivy not found on PATH, not bundled, download failed: %v", ErrUnavailable, err)
		}
		bin = r.res.binPath
	}

	outDir := opts.OutDir
	if outDir == "" {
		var err error
		outDir, err = os.MkdirTemp("", "codetective-trivy-")
		if err != nil {
			return "", err
		}
	} else if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", err
	}
	sarifPath := filepath.Join(outDir, "trivy.sarif")

	timeout := time.Duration(opts.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// single pass: vuln + misconfig + secret (research: never split runs)
	args := []string{
		"fs",
		"--scanners", "vuln,misconfig,secret",
		"--format", "sarif",
		"--output", sarifPath,
		"--quiet",
	}
	args = append(args, opts.ExtraArgs...)
	target := opts.RepoRoot
	if len(opts.ChangedFiles) > 0 {
		// trivy scans trees, not file lists — fall back to repo root;
		// diff scoping filters findings downstream instead
		target = opts.RepoRoot
	}
	args = append(args, target)

	cmd := exec.CommandContext(rctx, bin, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	// trivy vuln DB cache — honor env, default to user cache so repeated
	// local runs don't re-download the DB
	if os.Getenv("TRIVY_CACHE_DIR") == "" {
		if cache, err := os.UserCacheDir(); err == nil {
			cmd.Env = append(os.Environ(), "TRIVY_CACHE_DIR="+filepath.Join(cache, "codetective", "trivy"))
		}
	}
	runErr := cmd.Run()
	if rctx.Err() == context.DeadlineExceeded {
		return "", fmt.Errorf("trivy: timed out after %s", timeout)
	}
	if _, err := os.Stat(sarifPath); err == nil {
		return sarifPath, nil
	}
	if runErr != nil {
		return "", fmt.Errorf("trivy: %v: %s", runErr, tail(stderr.String(), 20))
	}
	return "", fmt.Errorf("trivy: no SARIF output: %s", tail(stderr.String(), 20))
}
