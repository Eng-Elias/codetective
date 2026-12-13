package publish

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBuildBodyFooterAndScanID(t *testing.T) {
	body, scanID := BuildBody("## report\n", BodyMeta{Version: "v1", ScanID: "abc", CommitSHA: "deadbeef"}, 0)
	for _, want := range []string{Sentinel, "## report", "codetective v1", "scan `abc`", "commit `deadbeef`"} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q:\n%s", want, body)
		}
	}
	if scanID != "abc" {
		t.Errorf("scanID = %q, want abc", scanID)
	}
}

func TestBuildBodyGeneratesScanID(t *testing.T) {
	_, scanID := BuildBody("x", BodyMeta{}, 0)
	if scanID == "" {
		t.Error("expected generated scan id")
	}
}

func TestTruncateCommentBodyKeepsUTF8(t *testing.T) {
	body := strings.Repeat("é", 100) // 2 bytes each
	out := TruncateCommentBody(body, 101)
	if len(out) > 101+len("\n\n> ⚠️") {
		t.Errorf("truncated body too long: %d", len(out))
	}
	if !utf8.ValidString(out) {
		t.Error("truncated body is not valid UTF-8")
	}
}

func TestValidateCommentMode(t *testing.T) {
	for mode, want := range map[string]string{"": "update", "create": "create", "update": "update", "replace": "replace"} {
		got, err := ValidateCommentMode(mode)
		if err != nil || got != want {
			t.Errorf("ValidateCommentMode(%q) = %q, %v; want %q", mode, got, err, want)
		}
	}
	if _, err := ValidateCommentMode("upsert"); err == nil {
		t.Error("expected error for unknown mode")
	}
}

func TestValidateTarget(t *testing.T) {
	good := Target{Token: "t", Owner: "o", Repo: "r", PR: 1}
	if err := ValidateTarget(good); err != nil {
		t.Errorf("valid target rejected: %v", err)
	}
	for name, mutate := range map[string]func(*Target){
		"token": func(t *Target) { t.Token = "" },
		"repo":  func(t *Target) { t.Repo = "" },
		"pr":    func(t *Target) { t.PR = 0 },
	} {
		bad := good
		mutate(&bad)
		if err := ValidateTarget(bad); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestTruncateStatusDescription(t *testing.T) {
	if got := TruncateStatusDescription(strings.Repeat("x", 200)); len([]rune(got)) > 140 {
		t.Errorf("status description not truncated: %d runes", len([]rune(got)))
	}
	if got := TruncateStatusDescription("short"); got != "short" {
		t.Errorf("short description changed: %q", got)
	}
}

func TestPermissionErrorUnwrap(t *testing.T) {
	base := errors.New("403 forbidden")
	err := &PermissionError{Provider: "gitlab", Err: base}
	if !errors.Is(err, base) {
		t.Error("PermissionError does not unwrap")
	}
	if !strings.Contains(err.Error(), "gitlab") {
		t.Errorf("error missing provider prefix: %v", err)
	}
}
