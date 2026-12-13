// Package commands parses '@codetective <command>' PR/issue comments
// into structured commands. Comment text is data only — it is never
// eval'd, never reaches config or shell.
package commands

import (
	"fmt"
	"regexp"
	"strings"
)

// Action is the parsed command kind.
type Action string

const (
	ActionNone    Action = ""        // no @codetective mention — not ours
	ActionHelp    Action = "help"    // usage text
	ActionReview  Action = "review"  // request a fresh review (workflow runs scan)
	ActionSummary Action = "summary" // request a fresh summary (workflow runs scan)
	ActionIgnore  Action = "ignore"  // suppress a finding by fingerprint
	ActionConfig  Action = "configuration"
)

// Command is one parsed directive.
type Command struct {
	Action Action
	Arg    string // fingerprint for ignore; "" otherwise
	Raw    string // matched mention, for logging
}

var mentionRe = regexp.MustCompile(`(?i)@codetective\b([^\n]*)`)

// fpRe validates fpv1 fingerprints — hex after the prefix.
var fpRe = regexp.MustCompile(`^fpv1:[0-9a-f]{8,64}$`)

// ValidFingerprint reports whether s looks like an fpv1 fingerprint.
func ValidFingerprint(s string) bool { return fpRe.MatchString(strings.ToLower(strings.TrimSpace(s))) }

// Parse extracts the first @codetective command from a comment body.
// Returns ActionNone when the bot is not mentioned. Unknown or
// malformed commands return an error whose text doubles as the
// user-facing reply.
func Parse(body string) (Command, error) {
	m := mentionRe.FindStringSubmatch(body)
	if m == nil {
		return Command{Action: ActionNone}, nil
	}
	rest := strings.TrimSpace(m[1])
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return Command{Action: ActionHelp, Raw: "@codetective"}, nil
	}
	verb := strings.ToLower(fields[0])
	switch verb {
	case "help", "?", "commands":
		return Command{Action: ActionHelp, Raw: "@codetective " + verb}, nil
	case "review", "re-review", "rereview":
		return Command{Action: ActionReview, Raw: "@codetective " + verb}, nil
	case "summary", "summarize":
		return Command{Action: ActionSummary, Raw: "@codetective " + verb}, nil
	case "configuration", "config":
		return Command{Action: ActionConfig, Raw: "@codetective " + verb}, nil
	case "ignore", "ignore-finding", "mute":
		if len(fields) < 2 {
			return Command{}, fmt.Errorf("`@codetective ignore` needs a finding fingerprint — copy the `fpv1:…` id from the report or JSON output")
		}
		fp := strings.ToLower(strings.TrimSpace(fields[1]))
		fp = strings.Trim(fp, "`'\"")
		if !ValidFingerprint(fp) {
			return Command{}, fmt.Errorf("`%s` does not look like a codetective fingerprint — expected `fpv1:<hex>` (visible in `--format json` output)", fields[1])
		}
		return Command{Action: ActionIgnore, Arg: fp, Raw: "@codetective ignore " + fp}, nil
	default:
		return Command{}, fmt.Errorf("unknown command `%s` — supported: review, summary, ignore <fp>, configuration, help", verb)
	}
}

// HelpText is the reply body for help/malformed commands.
const HelpText = `**codetective commands**

- "@codetective review" — run a fresh review of this change
- "@codetective summary" — regenerate the summary comment
- "@codetective ignore <fp>" — suppress a finding by fingerprint (persists in the baseline)
- "@codetective configuration" — show the effective review configuration
- "@codetective help" — this message`
