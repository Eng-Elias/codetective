package ai

import (
	"strings"
	"testing"
)

func TestSettingsSessionIDAuto(t *testing.T) {
	s, err := (Settings{Provider: ProviderOpenAICompat, SessionID: "auto"}).normalize()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s.SessionID, "codetective-") {
		t.Fatalf("auto session = %q", s.SessionID)
	}
	s2, _ := (Settings{Provider: ProviderOpenAICompat, SessionID: "auto"}).normalize()
	if s2.SessionID == s.SessionID {
		t.Fatal("two auto sessions should differ")
	}
	// literal passes through, empty stays empty
	lit, _ := (Settings{Provider: ProviderOpenAICompat, SessionID: "ses_fixed"}).normalize()
	if lit.SessionID != "ses_fixed" {
		t.Fatalf("literal session = %q", lit.SessionID)
	}
	none, _ := (Settings{Provider: ProviderOpenAICompat}).normalize()
	if none.SessionID != "" {
		t.Fatalf("empty session = %q", none.SessionID)
	}
}
