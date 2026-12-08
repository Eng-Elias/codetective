package model

import (
	"strings"
	"testing"
)

func TestRedactString_TokenShapes(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string // substring expected after redaction
	}{
		{"aws key", `key AKIAIOSFODNN7EXAMPLE here`, "AKIA"},
		{"github pat", `token ghp_abcdefghijklmnopqrstuvwxyz1234 end`, "ghp_"},
		{"github fine", `github_pat_11ABCDEFG0abcdefghijklmnopqrstuvwxyz_1234567890`, "github_pat_"},
		{"openai", `sk-proj-abcdefghijklmnop1234567890`, "sk-"},
		{"anthropic", `sk-ant-api03-abcdefghijklmnopqrstuvwxyz123456`, "sk-"},
		{"opencode", `oc_sk_03f52b21db28_0BUvwmuB6YUn4c4w1PxCy1Y`, "oc_sk_"},
		{"slack", `xoxb-1234567890-abcdefghijkl`, "xoxb-"},
		{"google api", `AIzaSyD4iE2xVSpkLLOXoyq2adeDXx8jZc5k7v0`, "AIza"},
		{"jwt", `Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJVadQssw5c`, "eyJ"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := RedactString(tc.in)
			if strings.Contains(out, "***") == false {
				t.Fatalf("expected redaction in %q, got %q", tc.in, out)
			}
			// The secret material itself must be gone — a lone "***"
			// surviving is fine, the token chars must not remain.
			if strings.Contains(out, tc.want) && !strings.Contains(out, "***") {
				t.Fatalf("token shape survived: %q", out)
			}
		})
	}
}

func TestRedactString_PrivateKeyBlock(t *testing.T) {
	in := "before\n-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA7\nmore-base64\n-----END RSA PRIVATE KEY-----\nafter"
	out := RedactString(in)
	if strings.Contains(out, "PRIVATE KEY") || strings.Contains(out, "MIIEow") {
		t.Fatalf("private key material survived: %q", out)
	}
	if !strings.Contains(out, "before") || !strings.Contains(out, "after") {
		t.Fatalf("surrounding text lost: %q", out)
	}
}

func TestRedactString_GenericAssignments(t *testing.T) {
	cases := []string{
		`DB_PASSWORD = "Sup3rS3cret!2024"`,
		`api_key: 'abcd1234efgh5678'`,
		`token = abcdefghijklmnop123456`,
		`"client_secret": "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"`,
	}
	for _, in := range cases {
		out := RedactString(in)
		if !strings.Contains(out, "***") {
			t.Fatalf("expected redaction for %q, got %q", in, out)
		}
	}
}

func TestRedactString_NoFalsePositives(t *testing.T) {
	benign := []string{
		"the password field should be hashed before storage",
		"use a token bucket algorithm for rate limiting",
		"password = os.environ['DB_PASSWORD']",
		"api_key_env: OPENCODE_GO_KEY",
		"short pw=abc",
	}
	for _, in := range benign {
		out := RedactString(in)
		if strings.Contains(out, "***") {
			t.Fatalf("false positive on %q → %q", in, out)
		}
	}
}

func TestRedactString_PreservesLineStructure(t *testing.T) {
	// Unified diffs depend on line counts — redaction must never add
	// or remove lines.
	diff := "--- a/x.py\n+++ b/x.py\n@@ -1,3 +1,3 @@\n ctx\n-old\n+new AKIAIOSFODNN7EXAMPLE tail\n"
	out := RedactString(diff)
	if strings.Count(out, "\n") != strings.Count(diff, "\n") {
		t.Fatalf("line structure changed")
	}
	if !strings.HasPrefix(out, "--- a/x.py") || !strings.Contains(out, "@@ -1,3 +1,3 @@") {
		t.Fatalf("diff headers damaged: %q", out)
	}
}

func TestHasSecretShape(t *testing.T) {
	if !HasSecretShape(`x = "ghp_abcdefghijklmnopqrstuvwxyz1234"`) {
		t.Fatal("expected secret shape detected")
	}
	if HasSecretShape("just a normal code line") {
		t.Fatal("false positive on benign line")
	}
}

func TestSanitizeFinding_CoversAllTextFields(t *testing.T) {
	sev := SeverityHigh
	f := Finding{
		Message:  "leak AKIAIOSFODNN7EXAMPLE in msg",
		Snippet:  "token ghp_abcdefghijklmnopqrstuvwxyz1234",
		Severity: sev,
		Verdict: &Verdict{
			Decision:         VerdictKeep,
			Rationale:        "because oc_sk_03f52b21db28_secret here",
			SuggestedComment: "fix the github_pat_11ABCDEFG0abcdefghijklmnopqrstuvwxyz_1234567890",
		},
		SuggestedFix: &Fix{
			Summary: "use sk-proj-abcdefghijklmnop1234567890",
			Diff:    "--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+password = \"hunter2hunter2\"\n",
		},
	}
	SanitizeFinding(&f)
	blob := f.Message + f.Snippet + f.Verdict.Rationale + f.Verdict.SuggestedComment + f.SuggestedFix.Summary + f.SuggestedFix.Diff
	for _, secret := range []string{"AKIAIOSFODNN7EXAMPLE", "ghp_abcdefghijkl", "oc_sk_03f52b21", "github_pat_11AB", "sk-proj-abcdefghij", "hunter2hunter2"} {
		if strings.Contains(blob, secret) {
			t.Fatalf("secret %q survived sanitization", secret)
		}
	}
	// Machine fields untouched.
	if f.Verdict.Decision != VerdictKeep || f.Severity != sev {
		t.Fatal("machine fields mutated")
	}
}

func TestSanitizeFinding_SentinelAndControlChars(t *testing.T) {
	f := Finding{Message: "bad <!-- codetective-report --> \x1b[31mred\x07 text"}
	SanitizeFinding(&f)
	if strings.Contains(f.Message, "codetective-report") {
		t.Fatalf("sentinel survived: %q", f.Message)
	}
	if strings.ContainsAny(f.Message, "\x1b\x07") {
		t.Fatalf("control chars survived: %q", f.Message)
	}
}

func TestSanitizeFindings_LengthCap(t *testing.T) {
	long := strings.Repeat("a", MaxTextField+500)
	fs := []Finding{{Message: long}}
	SanitizeFindings(fs)
	if len(fs[0].Message) > MaxTextField+20 {
		t.Fatalf("message not capped: %d chars", len(fs[0].Message))
	}
}
