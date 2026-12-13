package runners

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteBinaryVerifiesChecksum(t *testing.T) {
	// pick a pinned asset and craft content matching its hash by
	// temporarily overriding the pin — the point is the verify logic
	content := []byte("fake-scanner-binary")
	sum := sha256.Sum256(content)
	asset := "test-asset.bin"
	pinnedSHA256[asset] = hex.EncodeToString(sum[:])
	defer delete(pinnedSHA256, asset)

	dst := filepath.Join(t.TempDir(), "bin")
	url := "https://example.com/releases/v1/" + asset

	// correct hash passes
	if err := writeBinary(dst, bytes.NewReader(content), "", url, "test"); err != nil {
		t.Fatalf("valid content should pass: %v", err)
	}
	got, _ := os.ReadFile(dst)
	if !bytes.Equal(got, content) {
		t.Error("written content mismatch")
	}

	// wrong content fails closed
	pinnedSHA256[asset] = strings.Repeat("0", 64)
	if err := writeBinary(dst, bytes.NewReader(content), "", url, "test"); err == nil {
		t.Fatal("tampered hash must be rejected")
	} else if !strings.Contains(err.Error(), "mismatch") {
		t.Errorf("error should mention mismatch: %v", err)
	}

	// unknown asset fails closed
	if err := writeBinary(dst, bytes.NewReader(content), "", "https://example.com/unknown.bin", "test"); err == nil {
		t.Fatal("unpinned asset must be rejected")
	}
}

func TestPinnedHashesCoverAllAssets(t *testing.T) {
	// every URL a runner can construct must have a pinned hash
	for _, asset := range []string{
		opengrepAsset(), trivyAsset(), zizmorAsset(),
	} {
		if asset == "" {
			continue // platform unsupported — nothing to download
		}
		if _, ok := pinnedSHA256[asset]; !ok {
			t.Errorf("asset %q constructible but has no pinned SHA256", asset)
		}
	}
}
