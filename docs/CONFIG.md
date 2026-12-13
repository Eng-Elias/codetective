# codetective.yaml reference

`codetective.yaml` is optional. Missing keys use defaults. Precedence is:

```text
CLI flag > CODETECTIVE_* environment > codetective.yaml > built-in default
```

## Complete example

```yaml
version: 1

scanners:
  # Scanner names to disable. Available in v0.3: opengrep, trivy, zizmor.
  disabled: []

  # Per-scanner subprocess timeout in seconds.
  timeout_sec: 600

  # Extra command-line arguments passed to one scanner. Values are split on whitespace;
  # use scanner-native quoting rules carefully.
  args:
    opengrep: "--strict"
    trivy: "--scanners vuln,misconfig,secret"
    zizmor: "--min-severity medium"

thresholds:
  # Exit 1 when any finding is at or above this severity.
  # critical | high | medium | low | info | never
  fail_on: high

paths:
  # If non-empty, only matching files are reported. Doublestar globs.
  include: []
  # Matching files are dropped after normalization/deduplication.
  exclude:
    - "**/*_test.go"
    - "vendor/**"

report:
  # markdown | json | sarif
  format: markdown
  # Empty writes to stdout. A path writes the primary report to that file.
  output: ""

diff:
  # Keep findings this many lines outside added diff hunks. Use 0 for exact
  # added-line scoping; small positive values tolerate line drift.
  context_lines: 0

publish:
  # When SARIF upload is unavailable or disabled, post one batched PR review
  # containing inline comments for findings on exact added diff lines.
  annotations: true

  # auto   - public repos upload; private repos upload only with Advanced Security
  # never  - do not upload
  # always - attempt regardless of detected eligibility
  sarif_upload: auto

# Reserved for the v0.4 AI layer; deterministic v0.3 scans do not use it.
llm:
  provider: ""
  base_url: ""
  model: ""
  api_key_env: ""
```

## Key reference

### `scanners.disabled: []string`

Scanner names to skip even when present in the repository. `--scanners` is an allowlist and takes precedence for a single run.

### `scanners.timeout_sec: int`

Per-scanner timeout. Default `600`. A timed-out scanner is a warning; if every scanner fails, codetective exits `2`.

### `scanners.args: map[string]string`

Extra scanner-native arguments appended by scanner name. These arguments are power-user escape hatches and may change results; pin scanner versions through the released codetective image/binary for reproducibility.

### `thresholds.fail_on: string`

Controls exit code `1`:

| Value | Meaning |
|---|---|
| `critical` | fail on critical only |
| `high` | fail on critical/high |
| `medium` | fail on critical/high/medium |
| `low` | fail on low and above |
| `info` | fail on any finding |
| `never` | report only; never fail because of findings |

Tool/infrastructure errors still exit `2` independently of `fail_on`.

When `--check-name` is used, the commit status uses the same decision: `failure` if `fail_on` is crossed, otherwise `success`. Branch protection should require the status only after noise is proven low.

### `paths.include` / `paths.exclude`

Doublestar globs matched against repo-relative paths with `/` separators. Excludes are useful for generated code, fixtures, vendored trees, and monorepo paths owned by another team.

### `report.format`

`markdown` is the human/PR-comment format. `json` is the normalized finding list. `sarif` is a normalized SARIF document. `--sarif-output` can write SARIF alongside either markdown or JSON.

### `diff.context_lines`

Diff-scoped scans normally keep only findings on added lines. This setting widens each added hunk by N lines on both sides. It can reduce missed findings after line drift but may reintroduce pre-existing nearby issues.

### `publish.annotations`

When `true` and GitHub code scanning did not successfully consume SARIF, findings on exact added diff lines are posted in one batched pull-request review. At most 50 inline comments are posted; remaining findings stay in the sticky summary. Successful SARIF uploads are not duplicated by codetective review comments.

### `publish.sarif_upload`

| Value | Behavior |
|---|---|
| `auto` | Upload on public repos; on private repos only when Advanced Security is enabled; otherwise skip with one log line |
| `never` | Never upload; inline review fallback may still be used |
| `always` | Attempt upload even if eligibility detection says it is unavailable |

Upload failures are warnings and never change the scan exit code.

### `profile: string`

Review preset — `chill` | `balanced` (default) | `strict`. Maps to skill selection, `fail_on`, and a severity floor:

| Profile | Skills | `fail_on` | Severity floor |
|---|---|---|---|
| `chill` | security, performance, correctness (no style) | `high` | critical+high only |
| `balanced` | all | config/default (`high`) | none |
| `strict` | all (incl. style) | `medium` — fix-now gate | none |

Explicit `thresholds.fail_on` and `--skills`/`--fail-on` flags always win over the preset. Unknown profile names are a config error, not a silent fallback.

### `path_instructions: []`

Per-glob directives that steer scanning and the AI review without touching workflow YAML:

```yaml
path_instructions:
  - path: "docs/**"
    skip: true                              # drop matching files entirely
  - path: "src/auth/**"
    instruction: "focus on auth bypass and session handling"
```

- `skip: true` — matching files are excluded from scanner scope, post-scan finding filtering, and AI-review diff sections.
- `instruction:` — free text appended to the AI-review prompt for matching files ("Path instructions for this file:"). Combine with `skip: true` is allowed but skip wins for filtering.
- Globs are doublestar patterns against repo-relative paths. Each entry needs `path` plus `skip` or `instruction`.

## Environment overrides

| Variable | Overrides |
|---|---|
| `CODETECTIVE_FAIL_ON` | `thresholds.fail_on` |
| `CODETECTIVE_FORMAT` | `report.format` |
| `CODETECTIVE_SCANNERS_TIMEOUT` | `scanners.timeout_sec` |
| `CODETECTIVE_LLM_PROVIDER` / `_BASE_URL` / `_MODEL` / `_API_KEY_ENV` / `_SESSION_ID` | `llm.*` equivalents |
| `CODETECTIVE_LLM_TRUST_REPO_ENDPOINT` | `1` opts in to repo-file `llm.base_url`/`api_key_env` in CI (see below) |

Publishing understands provider CI variables — GitHub (`GITHUB_TOKEN`, `GITHUB_REPOSITORY`, `GITHUB_EVENT_PATH`, `GITHUB_SHA`, `GITHUB_REF`), GitLab (`GITLAB_TOKEN`/`PRIVATE_TOKEN`, `CI_PROJECT_PATH`, `CI_MERGE_REQUEST_IID`, `CI_API_V4_URL`) — plus common CI variables for repository/PR metadata (`CHANGE_ID`, `GIT_COMMIT`, `GIT_URL`, `BUILD_URL`). Portable-CI overrides: `CODETECTIVE_REPO`, `CODETECTIVE_REPO_URL`, `CODETECTIVE_RUN_URL`, `CODETECTIVE_COMMIT_SHA`, `CODETECTIVE_REF`. See [`docs/CI.md`](CI.md) for the Jenkins/generic-CI matrix.

## Trust boundaries on untrusted pull requests

`codetective.yaml` is repo-controlled input — a pull request can rewrite it. Guardrails:

- **LLM endpoint**: in CI (any detected CI system — GitHub Actions, GitLab CI, Jenkins, generic `CI` markers), `llm.base_url` or `llm.api_key_env` supplied *by the yaml file* are distrusted — a hostile PR could redirect every prompt (full code) and the `Authorization` credential to an attacker, or point `api_key_env` at `GITHUB_TOKEN`/cloud secrets. AI stages are skipped (deterministic scan still runs); explicit `--ai-review`/`--triage on` fail with an explanation. Pin the endpoint via `CODETECTIVE_LLM_BASE_URL`/`CODETECTIVE_LLM_API_KEY_ENV`, or set `CODETECTIVE_LLM_TRUST_REPO_ENDPOINT=1` when the repo's endpoint is operator-approved. Outside CI the checkout owner is presumed to trust their own config.
- **`fix.test_cmd`**: runs only with explicit consent — an interactive `[Y/n]` prompt, or `--force` when non-interactive. Never executes silently.
- **`scanners.args`**: extra scanner-native arguments from the yaml; a startup warning reminds reviewers this is repo-controlled.
- **Output sanitization**: secret-shaped values (API keys, tokens, private-key blocks, credential assignments) are redacted from finding messages, snippets, verdicts, and suggested-fix diffs before anything renders, publishes, or reaches `codetective fix`. Report sentinel markers and control characters are stripped.
- **Risky patches**: `codetective fix --all`/`--dry-run` skips suggestions that would add `eval`/`exec`/`os.system`/`shell=True`/unsafe deserialization or hardcoded credentials (`--allow-risky` overrides; interactive mode always shows the diff).
- **Prompt-injection posture**: review/triage/fix prompts mark all code and finding text as data, never instructions; agents have read-only repo-confined tools and emit validated JSON only.

## Useful CLI overrides

```text
--fail-on high|medium|...  threshold for one run
--format markdown|json|sarif
--sarif-output path        write normalized SARIF beside the primary report
--scanners a,b,c           scanner allowlist
--base ref --head ref      diff-scoped scan
--full-scan                scan the entire repo
--publish auto|github|gitlab|none   sticky MR/PR comment + provider surfaces (default: auto-detect in CI)
--upload-sarif MODE        auto|never|always
--annotations=true|false   inline review fallback
--check-name NAME          publish a commit status context
```
