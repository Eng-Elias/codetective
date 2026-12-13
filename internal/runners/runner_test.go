package runners

import "testing"

func TestRegistryHasOpengrep(t *testing.T) {
	found := false
	for _, r := range All() {
		if r.Name() == "opengrep" {
			found = true
		}
	}
	if !found {
		t.Error("opengrep not registered")
	}
}

func TestSelect(t *testing.T) {
	// empty = all enabled
	sel, err := Select("", nil)
	if err != nil || len(sel) == 0 {
		t.Fatalf("Select(\"\") = %v, %v", sel, err)
	}

	// explicit selection
	sel, err = Select("opengrep", nil)
	if err != nil || len(sel) != 1 || sel[0].Name() != "opengrep" {
		t.Fatalf("Select(opengrep) = %v, %v", sel, err)
	}

	// unknown scanner is an error
	if _, err := Select("nosuchscanner", nil); err == nil {
		t.Error("expected error for unknown scanner")
	}

	// disabled set applies to default selection
	sel, err = Select("", map[string]bool{"opengrep": true})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range sel {
		if r.Name() == "opengrep" {
			t.Error("opengrep should be disabled")
		}
	}
}

func TestOpengrepDetectAlwaysTrue(t *testing.T) {
	ok, _ := NewOpengrep().Detect(t.TempDir())
	if !ok {
		t.Error("opengrep should detect on any repo")
	}
}
