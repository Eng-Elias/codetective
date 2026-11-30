package runners

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ToolDesc describes how to locate and download one scanner binary.
type ToolDesc struct {
	Name          string // binary + scanner name
	PinnedVersion string // release tag, e.g. "v2.1.0"
	// URL builds the download URL for the current GOOS/GOARCH.
	// "" means no prebuilt binary for this platform.
	URL func() string
	// ArchiveMember: non-empty when the download is a .tar.gz and this
	// member should be extracted ("" = the download IS the binary).
	ArchiveMember string
	// VersionArgs: how to ask the binary for its version (["--version"] typical).
	VersionArgs []string
}

// binResolver implements the resolution chain shared by all runners:
// PATH → bundled next to our executable → user-cache download →
// repo-local .codetective/bin (dev convenience).
type binResolver struct {
	desc    ToolDesc
	binPath string
	version string
}

func newBinResolver(desc ToolDesc) *binResolver {
	if desc.VersionArgs == nil {
		desc.VersionArgs = []string{"--version"}
	}
	return &binResolver{desc: desc}
}

func (r *binResolver) path() string {
	if r.binPath != "" {
		return r.binPath
	}
	if p, err := exec.LookPath(r.desc.Name); err == nil {
		return r.setBin(p)
	}
	if exe, err := os.Executable(); err == nil {
		for _, p := range []string{
			filepath.Join(filepath.Dir(exe), r.desc.Name),
			filepath.Join(filepath.Dir(exe), "bin", r.desc.Name),
		} {
			if isExecutable(p) {
				return r.setBin(p)
			}
		}
	}
	if p := r.cachedPath(); isExecutable(p) {
		return r.setBin(p)
	}
	if wd, err := os.Getwd(); err == nil {
		p := filepath.Join(wd, ".codetective", "bin", r.desc.Name)
		if isExecutable(p) {
			return r.setBin(p)
		}
	}
	return ""
}

func (r *binResolver) setBin(p string) string {
	r.binPath = p
	out, err := exec.Command(p, r.desc.VersionArgs...).Output()
	if err == nil {
		r.version = strings.TrimSpace(firstLine(string(out)))
	}
	return p
}

func (r *binResolver) cachedPath() string {
	cache, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(cache, "codetective", "bin", r.desc.Name)
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// download fetches the pinned release into the user cache. Binaries are
// distributed unmodified; license attribution lives in packaging/NOTICES.md.
func (r *binResolver) download(ctx context.Context) error {
	if r.path() != "" {
		return nil
	}
	url := r.desc.URL()
	if url == "" {
		return fmt.Errorf("%s: no prebuilt binary for this platform", r.desc.Name)
	}
	dest := r.cachedPath()
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("%s download: %w", r.desc.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s download: HTTP %d from %s", r.desc.Name, resp.StatusCode, url)
	}

	tmp := dest + ".tmp"
	if err := writeBinary(tmp, resp.Body, r.desc.ArchiveMember); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("%s download: %w", r.desc.Name, err)
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	r.setBin(dest)
	return nil
}

// writeBinary writes the response to dst, extracting archiveMember
// from a .tar.gz when named, otherwise copying verbatim.
func writeBinary(dst string, body io.Reader, archiveMember string) error {
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	if archiveMember == "" {
		_, err = io.Copy(f, body)
		return err
	}
	gz, err := gzip.NewReader(body)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	base := filepath.Base(archiveMember)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return fmt.Errorf("member %q not found in archive", archiveMember)
		}
		if err != nil {
			return err
		}
		if filepath.Base(hdr.Name) == base && hdr.Typeflag == tar.TypeReg {
			_, err = io.Copy(f, tr)
			return err
		}
	}
}

func isExecutable(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Mode()&0o111 != 0
}
