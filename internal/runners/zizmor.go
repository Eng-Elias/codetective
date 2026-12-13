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

// Pinned zizmor release — keep in sync with packaging/tools.lock.
const ZizmorPinnedVersion = "v1.33.1"

func init() { register(NewZizmor()) }

type zizmorRunner struct {
	res *binResolver
}

func NewZizmor() Runner {
	return &zizmorRunner{res: newBinResolver(ToolDesc{
		Name:          "zizmor",
		PinnedVersion: ZizmorPinnedVersion,
		URL: func() string {
			asset := zizmorAsset()
			if asset == "" {
				return ""
			}
			return fmt.Sprintf("https://github.com/zizmorcore/zizmor/releases/download/%s/%s", ZizmorPinnedVersion, asset)
		},
		ArchiveMember: "zizmor",
		VersionArgs:   []string{"--version"},
	})}
}

func zizmorAsset() string {
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		return "zizmor-x86_64-unknown-linux-gnu.tar.gz"
	}
	if runtime.GOOS == "linux" && runtime.GOARCH == "arm64" {
		return "zizmor-aarch64-unknown-linux-gnu.tar.gz"
	}
	if runtime.GOOS == "darwin" {
		if runtime.GOARCH == "arm64" {
			return "zizmor-aarch64-apple-darwin.tar.gz"
		}
		return "zizmor-x86_64-apple-darwin.tar.gz"
	}
	return ""
}

func (r *zizmorRunner) install(ctx context.Context) error { return r.res.download(ctx) }

func (r *zizmorRunner) Name() string    { return "zizmor" }
func (r *zizmorRunner) Version() string { r.res.path(); return r.res.version }

// Detect: zizmor audits GitHub Actions — skip repos without workflows.
func (r *zizmorRunner) Detect(repoRoot string) (bool, string) {
	st, err := os.Stat(filepath.Join(repoRoot, ".github", "workflows"))
	if err == nil && st.IsDir() {
		return true, ".github/workflows present"
	}
	return false, "no .github/workflows"
}

func (r *zizmorRunner) Run(ctx context.Context, opts RunOpts) (string, error) {
	bin := r.res.path()
	if bin == "" {
		if err := r.res.download(ctx); err != nil {
			return "", fmt.Errorf("%w: zizmor not found on PATH, not bundled, download failed: %v", ErrUnavailable, err)
		}
		bin = r.res.binPath
	}

	outDir := opts.OutDir
	if outDir == "" {
		var err error
		outDir, err = os.MkdirTemp("", "codetective-zizmor-")
		if err != nil {
			return "", err
		}
	} else if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", err
	}
	sarifPath := filepath.Join(outDir, "zizmor.sarif")

	timeout := time.Duration(opts.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// zizmor writes SARIF to stdout only — capture it ourselves.
	// --offline keeps scans deterministic/no-network in CI.
	target := filepath.Join(opts.RepoRoot, ".github", "workflows")
	args := []string{"--format", "sarif", "--offline", "--no-progress", target}
	args = append(args, opts.ExtraArgs...)

	cmd := exec.CommandContext(rctx, bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	if rctx.Err() == context.DeadlineExceeded {
		return "", fmt.Errorf("zizmor: timed out after %s", timeout)
	}
	// zizmor exits non-zero when findings exist; SARIF-on-stdout is the contract
	if stdout.Len() > 0 && bytes.HasPrefix(bytes.TrimSpace(stdout.Bytes()), []byte("{")) {
		if err := os.WriteFile(sarifPath, stdout.Bytes(), 0o644); err != nil {
			return "", err
		}
		return sarifPath, nil
	}
	if runErr != nil {
		return "", fmt.Errorf("zizmor: %v: %s", runErr, tail(stderr.String(), 20))
	}
	return "", fmt.Errorf("zizmor: no SARIF output: %s", tail(stderr.String(), 20))
}
