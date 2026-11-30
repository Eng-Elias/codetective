package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadMissingFileDefaults(t *testing.T) {
	cfg, err := Load(t.TempDir())
	if err != nil {
		t.Fatalf("Load on empty dir: %v", err)
	}
	if len(cfg.DisabledSet()) != 0 {
		t.Error("expected no disabled scanners by default")
	}
}

func TestLoadDisabled(t *testing.T) {
	dir := t.TempDir()
	content := "scanners:\n  disabled: [zizmor]\n  timeout_sec: 30\n"
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.DisabledSet()["zizmor"] {
		t.Error("zizmor should be disabled")
	}
	if cfg.Scanners.TimeoutSec != 30 {
		t.Errorf("timeout = %d, want 30", cfg.Scanners.TimeoutSec)
	}
}
