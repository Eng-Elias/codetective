package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Eng-Elias/codetective/internal/baseline"
	"github.com/Eng-Elias/codetective/internal/cienv"
	"github.com/Eng-Elias/codetective/internal/commands"
	"github.com/Eng-Elias/codetective/internal/config"
	"github.com/Eng-Elias/codetective/internal/publish/registry"
)

// commandResult is the machine-readable stdout contract for CI workflows
// (GHA issue_comment). `action` tells the workflow what to do next:
// "none" (not our comment), "scan" (run a fresh scan), "reply" (done).
type commandResult struct {
	Action string `json:"action"`
	Reply  string `json:"reply,omitempty"`
	Posted bool   `json:"posted"`
	URL    string `json:"url,omitempty"`
	Error  string `json:"error,omitempty"`
}

// ghEvent mirrors the subset of the GitHub issue_comment webhook payload
// the command handler needs. GitLab MR-note webhooks are not parsed here —
// pass --body directly.
type ghEvent struct {
	Comment struct {
		Body              string `json:"body"`
		AuthorAssociation string `json:"author_association"`
	} `json:"comment"`
	Issue struct {
		Number int `json:"number"`
	} `json:"issue"`
	PullRequest *struct {
		Number int `json:"number"`
	} `json:"pull_request"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}

func commandCmd() *cobra.Command {
	var (
		bodyFlag     string
		eventFile    string
		repoFlag     string
		prFlag       int
		providerFlag string
		tokenFlag    string
		baselineFlag string
		configDir    string
		shaFlag      string
		dryRun       bool
		anyAuthor    bool
	)
	cmd := &cobra.Command{
		Use:   "command",
		Short: "Handle an '@codetective' PR/MR comment command",
		Long: `Parses '@codetective <command>' from a PR/MR comment and acts on it.

Intended for CI: GHA 'issue_comment' workflows pass the webhook payload via
--event-file (or the comment body via --body). The handler is read-only on
the comment text — it is never eval'd and never reaches config or shell.

Output is a single JSON object on stdout:
  {"action":"none|scan|reply","reply":"...","posted":bool,"url":"...","error":"..."}

Exit code is 0 even when posting fails — the workflow should inspect the
JSON 'posted'/'error' fields rather than rely on the exit code.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCommand(commandOpts{
				body: bodyFlag, eventFile: eventFile, repo: repoFlag,
				pr: prFlag, provider: providerFlag, token: tokenFlag,
				baseline: baselineFlag, configDir: configDir, sha: shaFlag,
				dryRun: dryRun, anyAuthor: anyAuthor,
			})
		},
	}
	cmd.Flags().StringVar(&bodyFlag, "body", "", "raw comment body (alternative to --event-file)")
	cmd.Flags().StringVar(&eventFile, "event-file", "", "path to a GitHub issue_comment webhook JSON payload")
	cmd.Flags().StringVar(&repoFlag, "repo", "", "owner/repo or GitLab project path override")
	cmd.Flags().IntVar(&prFlag, "pr", 0, "PR/MR number override")
	cmd.Flags().StringVar(&providerFlag, "provider", "auto", "publish provider: auto|github|gitlab|none")
	cmd.Flags().StringVar(&tokenFlag, "token", "", "SCM token override (env vars are used otherwise)")
	cmd.Flags().StringVar(&baselineFlag, "baseline", "", "baseline path for 'ignore' persistence (env CODETECTIVE_BASELINE)")
	cmd.Flags().StringVar(&configDir, "config", ".", "repo root for codetective.yaml ('configuration' command)")
	cmd.Flags().StringVar(&shaFlag, "sha", "", "commit SHA recorded as last_seen for 'ignore'")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "compute the reply but do not post it")
	cmd.Flags().BoolVar(&anyAuthor, "allow-any-author", false, "skip the author_association check for 'ignore' (workflow already verified permissions)")
	return cmd
}

type commandOpts struct {
	body, eventFile, repo, provider, token, baseline, configDir, sha string
	pr                                                               int
	dryRun, anyAuthor                                                bool
}

func runCommand(o commandOpts) error {
	body, repo, pr, authorAssoc, err := resolveCommandInput(o)
	if err != nil {
		return err
	}
	res := commandResult{}

	parsed, perr := commands.Parse(body)
	switch {
	case perr != nil:
		// Parse returns ActionNone alongside errors — check err first.
		res.Action = "reply"
		res.Reply = commands.HelpText + "\n\n> " + perr.Error()
	case parsed.Action == commands.ActionNone:
		res.Action = "none"
	case parsed.Action == commands.ActionHelp:
		res.Action = "reply"
		res.Reply = commands.HelpText
	case parsed.Action == commands.ActionConfig:
		res.Action = "reply"
		res.Reply = configurationReply(o.configDir)
	case parsed.Action == commands.ActionReview || parsed.Action == commands.ActionSummary:
		// The workflow decides whether/how to re-run the scan; the reply
		// just acknowledges so the author isn't left wondering.
		res.Action = "scan"
		res.Reply = fmt.Sprintf("**codetective** — queued a fresh %s. Results will appear on the next scan.", parsed.Action)
	case parsed.Action == commands.ActionIgnore:
		res.Action = "reply"
		// 'ignore' mutates persisted state — on GitHub event payloads,
		// require a trusted author_association so external commenters
		// cannot suppress findings on fork PRs. --body/GitLab flows carry
		// no association; the workflow must enforce permissions itself
		// (or pass --allow-any-author after checking).
		if !o.anyAuthor && o.eventFile != "" && !trustedAuthorAssoc(authorAssoc) {
			res.Reply = "**codetective** — sorry, `@codetective ignore` requires write access to this repository."
		} else {
			res.Reply = ignoreReply(o, parsed.Arg)
		}
	}

	if res.Reply != "" && !o.dryRun {
		posted, url, perr := postReply(o, repo, pr, res.Reply)
		res.Posted = posted
		res.URL = url
		if perr != nil {
			res.Error = perr.Error()
		}
	}

	out, _ := json.Marshal(res)
	fmt.Println(string(out))
	return nil
}

// resolveCommandInput pulls the comment body plus repo/PR hints from
// --body or a GitHub issue_comment webhook payload. authorAssoc is the
// comment's author_association ("" when --body was used or the payload
// lacks it).
func resolveCommandInput(o commandOpts) (body, repo string, pr int, authorAssoc string, err error) {
	repo, pr = o.repo, o.pr
	body = strings.TrimSpace(o.body)
	if o.eventFile != "" {
		raw, rerr := os.ReadFile(o.eventFile)
		if rerr != nil {
			return "", "", 0, "", fmt.Errorf("read --event-file: %w", rerr)
		}
		var ev ghEvent
		if jerr := json.Unmarshal(raw, &ev); jerr != nil {
			return "", "", 0, "", fmt.Errorf("parse --event-file: %w", jerr)
		}
		if body == "" {
			body = ev.Comment.Body
		}
		authorAssoc = ev.Comment.AuthorAssociation
		if repo == "" {
			repo = ev.Repository.FullName
		}
		if pr == 0 {
			pr = ev.Issue.Number
			if ev.PullRequest != nil {
				pr = ev.PullRequest.Number
			}
		}
	}
	if repo == "" {
		repo = os.Getenv("GITHUB_REPOSITORY")
	}
	if pr == 0 {
		if n := os.Getenv("PR_NUMBER"); n != "" {
			fmt.Sscanf(n, "%d", &pr)
		}
		if pr == 0 {
			if n := os.Getenv("CHANGE_ID"); n != "" {
				fmt.Sscanf(n, "%d", &pr)
			}
		}
	}
	return body, repo, pr, authorAssoc, nil
}

// trustedAuthorAssoc reports whether a GitHub author_association value
// denotes a repo member allowed to mutate codetective state.
func trustedAuthorAssoc(assoc string) bool {
	switch strings.ToUpper(strings.TrimSpace(assoc)) {
	case "OWNER", "MEMBER", "COLLABORATOR":
		return true
	}
	return false
}

// postReply resolves a provider client and posts the reply comment.
// Failures degrade to posted=false — the reply text is still emitted in
// the JSON so the workflow can fall back (e.g. echo it into the log).
func postReply(o commandOpts, repo string, pr int, reply string) (bool, string, error) {
	name := strings.ToLower(strings.TrimSpace(o.provider))
	if name == "" || name == "auto" {
		name = registry.Auto()
	}
	if name == "" || name == "none" {
		// Jenkins/generic CI: try the git remote host before giving up.
		if remote := cienv.RepoRemote("."); remote != "" {
			name = registry.ProviderForRemote(remote)
		}
	}
	if name == "" || name == "none" {
		return false, "", fmt.Errorf("no publish provider detected — pass --provider or run in CI with SCM env vars")
	}
	p, err := registry.Lookup(name)
	if err != nil {
		return false, "", err
	}
	target, err := p.ResolveTarget(repo, pr, o.token)
	if err != nil {
		return false, "", fmt.Errorf("resolve %s target: %w", name, err)
	}
	client, err := p.NewClient(target, "", version)
	if err != nil {
		return false, "", err
	}
	res, err := client.Reply(context.Background(), reply)
	if err != nil {
		return false, "", err
	}
	return true, res.URL, nil
}

// configurationReply summarizes the effective codetective.yaml for the
// 'configuration' command. Comment text never reaches this path.
func configurationReply(configDir string) string {
	cfg, err := config.Load(configDir)
	if err != nil {
		return fmt.Sprintf("**codetective configuration**\n\nCould not load `codetective.yaml`: %s", err)
	}
	spec, _ := cfg.ResolveProfile()
	var b strings.Builder
	b.WriteString("**codetective configuration**\n\n")
	b.WriteString("```yaml\nprofile: " + publishFirst(cfg.Profile, "balanced") + "\n")
	b.WriteString("fail_on: " + cfg.Thresholds.FailOn + "\n")
	if spec.Skills != "" {
		b.WriteString("profile skills: " + spec.Skills + "\n")
	}
	if spec.MinSeverity != "" {
		b.WriteString("min severity: " + string(spec.MinSeverity) + "\n")
	}
	if cfg.LLM.Enabled() {
		b.WriteString("llm: " + cfg.LLM.Provider + " / " + cfg.LLM.ModelFor("review") + "\n")
	}
	b.WriteString("```\n")
	if len(cfg.PathInstructions) > 0 {
		b.WriteString("\n**path_instructions:**\n")
		for _, pi := range cfg.PathInstructions {
			desc := pi.Instruction
			if pi.Skip {
				desc = "skip"
			}
			b.WriteString(fmt.Sprintf("- `%s` — %s\n", pi.Path, desc))
		}
	}
	if len(cfg.Paths.Exclude) > 0 {
		b.WriteString("\n**paths.exclude:**\n")
		for _, g := range cfg.Paths.Exclude {
			b.WriteString("- `" + g + "`\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func publishFirst(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

// ignoreReply persists an ignore marker into the baseline so the finding
// stays suppressed across re-scans.
func ignoreReply(o commandOpts, fp string) string {
	path := o.baseline
	if path == "" {
		path = os.Getenv("CODETECTIVE_BASELINE")
	}
	if path == "" {
		return fmt.Sprintf("**codetective** — cannot persist ignore for `%s`: no baseline configured. Set `--baseline`/`CODETECTIVE_BASELINE` (see docs/CI.md#baseline).", fp)
	}
	if !filepath.IsAbs(path) {
		abs, err := filepath.Abs(path)
		if err == nil {
			path = abs
		}
	}
	sha := o.sha
	if sha == "" {
		sha = cienv.CommitSHA()
	}
	if err := baseline.Ignore(path, fp, sha); err != nil {
		return fmt.Sprintf("**codetective** — failed to record ignore for `%s`: %s", fp, err)
	}
	return fmt.Sprintf("**codetective** — ignored `%s`. The finding will be suppressed on subsequent scans (baseline: `%s`).", fp, path)
}
