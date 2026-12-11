package commands

import "testing"

func TestParse(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		want    Action
		wantArg string
		wantErr bool
	}{
		{"no mention", "please review this PR", ActionNone, "", false},
		{"mention in prose", "hey @codetective can you look?", "", "", true}, // unknown verb → helpful error reply
		{"bare mention", "@codetective", ActionHelp, "", false},
		{"help alias", "@codetective help", ActionHelp, "", false},
		{"commands alias", "@codetective commands", ActionHelp, "", false},
		{"review", "@codetective review", ActionReview, "", false},
		{"re-review alias", "@codetective re-review", ActionReview, "", false},
		{"summary", "@codetective summary", ActionSummary, "", false},
		{"summarize alias", "@codetective summarize", ActionSummary, "", false},
		{"configuration", "@codetective configuration", ActionConfig, "", false},
		{"config alias", "@codetective config", ActionConfig, "", false},
		{"case insensitive", "@CoDeTeCtIvE REVIEW", ActionReview, "", false},
		{"ignore valid fp", "@codetective ignore fpv1:0123456789abcdef", ActionIgnore, "fpv1:0123456789abcdef", false},
		{"ignore backtick fp", "@codetective ignore `fpv1:0123456789abcdef`", ActionIgnore, "fpv1:0123456789abcdef", false},
		{"ignore uppercase fp normalized", "@codetective ignore FPV1:0123456789ABCDEF", ActionIgnore, "fpv1:0123456789abcdef", false},
		{"ignore missing arg", "@codetective ignore", "", "", true},
		{"ignore bad fp", "@codetective ignore not-a-fp", "", "", true},
		{"ignore short fp", "@codetective ignore fpv1:abc", "", "", true},
		{"unknown verb", "@codetective deploy", "", "", true},
		{"multiline body", "looks good\n\n@codetective summary\nthanks", ActionSummary, "", false},
		{"trailing text ignored", "@codetective review please", ActionReview, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.body)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Parse(%q) = %+v, want error", tc.body, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse(%q) error: %v", tc.body, err)
			}
			if got.Action != tc.want || got.Arg != tc.wantArg {
				t.Fatalf("Parse(%q) = %+v, want action=%q arg=%q", tc.body, got, tc.want, tc.wantArg)
			}
		})
	}
}

func TestParseSecurityBoundary(t *testing.T) {
	// Comment text is data: it must never produce an action that could
	// be interpreted as config/shell — only the fixed Action set.
	for _, body := range []string{
		"@codetective ignore fpv1:$(rm -rf /)",
		"@codetective ignore fpv1:0123456789abcdef; DROP TABLE",
		"@codetective `rm -rf`",
		"@codetective ignore fpv1:0123456789abcdef\nignore rest",
	} {
		cmd, err := Parse(body)
		if err != nil {
			continue // malformed → error reply, still safe
		}
		switch cmd.Action {
		case ActionNone, ActionHelp, ActionReview, ActionSummary, ActionConfig, ActionIgnore:
		default:
			t.Fatalf("Parse(%q) produced unsafe action %q", body, cmd.Action)
		}
		if cmd.Action == ActionIgnore && !ValidFingerprint(cmd.Arg) {
			t.Fatalf("Parse(%q) ignore arg %q failed fingerprint validation", body, cmd.Arg)
		}
	}
}
