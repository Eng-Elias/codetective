# CI/CD integration

Codetective runs the same engine locally, in GitHub Actions, and inside Docker on any CI. Pull-request scans should use diff scoping; scheduled audits can use `--full-scan`.

## GitHub Action

```yaml
name: codetective

on:
  pull_request:

permissions:
  contents: read
  pull-requests: write
  security-events: write # optional; needed for SARIF code-scanning upload
  statuses: write        # optional; needed when check_name is set

concurrency:
  group: codetective-pr-${{ github.event.pull_request.number }}
  cancel-in-progress: true

jobs:
  review:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0

      - uses: Eng-Elias/codetective-action@v1
        with:
          token: ${{ secrets.GITHUB_TOKEN }}
          scanners: opengrep,trivy,zizmor
          fail_on: high
          format: markdown
```

The action implementation and action-specific README live in [`Eng-Elias/codetective-action`](https://github.com/Eng-Elias/codetective-action). The root action in this repository remains available as `Eng-Elias/codetective@v0.3.3` with the same inputs.

`fetch-depth: 0` is required for reliable pull-request diff scoping. Without the merge base, `--base` can fail on shallow checkouts.

### Action inputs

| Input | Default | Meaning |
|---|---:|---|
| `token` | `github.token` | Token used for the sticky PR comment |
| `version` | `v0.3.3` | Pinned codetective release binary |
| `scanners` | all enabled | Comma-separated scanner selection |
| `fail_on` | `high` | Exit 1 at or above this severity |
| `base` | PR base SHA | Diff base ref/SHA |
| `head` | PR head SHA | Diff head ref/SHA |
| `format` | `markdown` | Report file format: `markdown`, `json`, `sarif` |
| `publish` | `true` | Post/update the sticky comment on PR events |
| `annotations` | config/default `true` | Post one batched review with inline diff comments (`true`/`false`) |
| `sarif_upload` | config/default `auto` | Upload normalized SARIF to code scanning (`auto`/`never`/`always`) |
| `check_name` | empty/off | Publish a commit status context with this name |
| `full_scan` | `false` | Disable diff scoping |
| `path` | `.` | Repository path to scan |

### Action outputs

| Output | Meaning |
|---|---|
| `findings_count` | Number of normalized findings |
| `sarif_path` | Normalized SARIF file, always written by the action |
| `exit_code` | Codetective exit code (`0`, `1`, or `2`) |
| `report_path` | Report in the requested `format` |

The action downloads the pinned release binary, verifies its checksum, installs pinned scanner binaries, scans once, writes normalized SARIF, and publishes one sticky comment on pull requests. It never rebuilds the Go binary on the runner.

When SARIF upload is unavailable, skipped, or fails, codetective publishes findings inline as a fallback when their exact line is present in the PR diff. All fallback inline comments are submitted in **one batch review API call** (capped at 50 comments); off-diff findings and overflow remain in the sticky summary, so no finding is lost. Successful code-scanning uploads already render inline, so codetective does not duplicate them with its own review comments. `publish.annotations: false` disables the fallback.

SARIF upload is tier-gated in `auto` mode: public repositories upload directly; private repositories upload only when GitHub Advanced Security is enabled; otherwise codetective logs one skip line. `always` forces an attempt and `never` disables it. Upload failures are warnings and never change the scan exit code. SARIF processing is eventually consistent, so codetective does not poll or re-fetch the upload in the same run. Grant `security-events: write` when upload is desired.

When `check_name` is set, codetective creates a GitHub commit status after scanning. The status is `failure` exactly when the `fail_on` threshold is crossed and `success` otherwise, so branch protection and the process exit code stay consistent. Require the check in branch protection only after noise is proven low; flaky required checks train users to bypass them. Grant `statuses: write` when using this feature.

Forked pull requests receive a read-only GitHub token. Codetective still prints the report and exits according to findings; comment, annotation, SARIF, and commit-status publishing degrade to warnings when GitHub rejects the writes.

`version: local` is a development mode: the action uses a `codetective` binary already on `PATH` instead of downloading a release. The dogfood workflow uses this to test the exact PR binary.

### Recommended concurrency

Use one concurrency group per pull request so a new push replaces the older in-progress review:

```yaml
concurrency:
  group: codetective-pr-${{ github.event.pull_request.number }}
  cancel-in-progress: true
```

For branch/schedule scans, use the ref or workflow name instead:

```yaml
concurrency:
  group: codetective-${{ github.ref }}
  cancel-in-progress: true
```

### Trivy database cache

Trivy downloads its vulnerability database on cold runners. Cache it between GitHub Actions runs:

```yaml
- uses: actions/cache@v4
  with:
    path: ~/.cache/trivy
    key: trivy-db-${{ runner.os }}-${{ github.run_id }}
    restore-keys: trivy-db-${{ runner.os }}-
```

## codetective.yaml in CI

A minimal CI config is usually unnecessary — defaults are already CI-friendly. When a config is needed, start with:

```yaml
version: 1
scanners:
  disabled: []
  timeout_sec: 600
thresholds:
  fail_on: high
paths:
  exclude:
    - "**/*_test.go"
    - "vendor/**"
diff:
  context_lines: 0
publish:
  annotations: true       # batch inline PR review comments on diff lines
  sarif_upload: auto      # auto | never | always
report:
  format: markdown
```

Action inputs override the config for `scanners`, `fail_on`, output format, annotations, SARIF upload, and commit status when set. Config path excludes, scanner args, and diff context are still respected. See [`docs/CONFIG.md`](CONFIG.md) for the full `codetective.yaml` reference.

Ready-to-copy stubs also live in [`docs/examples/codetective-gitlab-ci.yml`](examples/codetective-gitlab-ci.yml) and [`docs/examples/Jenkinsfile`](examples/Jenkinsfile).

## Docker image

The image contains `codetective`, the ruleset, and SHA256-verified pinned builds of opengrep, trivy, and zizmor:

```sh
docker run --rm \
  -v "$PWD:/scan" \
  -v codetective-trivy-cache:/cache/trivy \
  ghcr.io/eng-elias/codetective:v0.3.3 \
  scan /scan --full-scan
```

`ghcr.io/eng-elias/codetective:latest` tracks the newest release. Moving minor/major tags such as `v0.3` and `v0` are also published; use the full version tag or a digest for reproducible CI.

The image is platform-agnostic: the same binary auto-detects GitHub vs GitLab from CI environment variables, so GitLab CI, Jenkins, or any Docker-capable CI can run it unchanged — see the platform examples below.

For air-gapped/isolated networks, build with `--build-arg TRIVY_AIRGAP=true` to bake the trivy vulnerability DB into the image — see [`docs/AIRGAP.md`](AIRGAP.md).

## GitLab CI example

On merge-request pipelines codetective auto-detects GitLab (`--publish` defaults to `auto`) and publishes:

- one sticky MR note with the same create/update/replace semantics as the GitHub comment,
- `gl-code-quality-report.json` at the repo root, surfaced by GitLab's code-quality widget through `artifacts:reports:codequality`,
- inline diff discussions on findings whose lines are in the MR diff (capped at 50 per run, deduplicated by fingerprint across pushes),
- a commit status when `--check-name` is set (GitLab commit-status API).

`CI_JOB_TOKEN` can write pipeline artifacts but **cannot** post MR notes. Set `GITLAB_TOKEN` to a project access token (role Developer or higher, scope `api`) or a personal access token. Without it, auto mode logs a warning and the scan exit code is unchanged; explicit `--publish gitlab` fails fast with instructions.

A ready-to-copy template lives in [`docs/examples/codetective-gitlab-ci.yml`](examples/codetective-gitlab-ci.yml):

```yaml
codetective:
  image:
    name: ghcr.io/eng-elias/codetective:v0.5.0
    entrypoint: [""]
  stage: test
  variables:
    GITLAB_TOKEN: "$CODETECTIVE_GITLAB_TOKEN" # masked CI/CD variable
  script:
    - |
      if [ -n "${CI_MERGE_REQUEST_DIFF_BASE_SHA:-}" ]; then
        codetective scan "$CI_PROJECT_DIR" \
          --base "$CI_MERGE_REQUEST_DIFF_BASE_SHA" \
          --head "$CI_COMMIT_SHA" \
          --fail-on high \
          --publish auto
      else
        codetective scan "$CI_PROJECT_DIR" --full-scan --fail-on high
      fi
  artifacts:
    when: always
    reports:
      codequality: gl-code-quality-report.json
```

Branch (non-MR) pipelines scan and gate but do not publish in v0.5 — there is no MR to comment on. SARIF upload is GitHub-only; GitLab findings appear in the sticky note, diff discussions, and the code-quality report instead.

### GitLab CI security scanning gap

`zizmor` audits GitHub Actions workflows only — there is no equivalent `.gitlab-ci.yml` security scanner in the stack today, so GitLab pipelines get no CI-config audit findings. This is a known gap tracked as a future rules contribution (a `gitlab-ci` rules pack or a dedicated scanner); until then, rely on GitLab's own CI lint and the deterministic scanners that do run on GitLab.

## Jenkins and generic CI

Jenkins is a CI runner, not a PR host — codetective publishes back to the SCM provider (GitHub or GitLab) through the same provider abstraction, with **no Jenkins plugin required**. A ready-to-copy declarative multibranch [`Jenkinsfile`](examples/Jenkinsfile) is included.

### How detection works on Jenkins

`--publish` defaults to `auto`. On a Jenkins multibranch change-request build codetective resolves everything from standard env vars:

| Need | Source |
|---|---|
| SCM provider | git remote host (`github.com` → GitHub, `gitlab.com` → GitLab); self-hosted/Enterprise needs explicit `--publish` |
| Repo slug / project path | git remote URL → `owner/repo` or `namespace/project` |
| PR/MR number | `CHANGE_ID` (also `PR_NUMBER`, `ghprbPullId`, …) |
| Tested commit SHA | `GIT_COMMIT` |
| Run link for statuses | `BUILD_URL` |
| Token | `GITHUB_TOKEN` / `GITLAB_TOKEN` env or `--token` |

The remote-based provider detection only runs on **change-request builds** (`CHANGE_ID`/PR context present), so plain branch pipelines stay silent — matching the MR/PR-scoped publishing model.

### Generic CI matrix

| CI | Command shape | Publishes |
|---|---|---|
| Jenkins multibranch + GitHub | `scan /scan --publish auto --check-name codetective` | Sticky PR comment, inline annotations, commit status on `GIT_COMMIT` linking `BUILD_URL` |
| Jenkins multibranch + GitLab | same | Sticky MR note, `gl-code-quality-report.json` artifact, diff discussions, commit status |
| Generic shell + GitHub | `codetective scan . --repo owner/name --pr 123 --publish github` | Same as above; every value can come from flags or `CODETECTIVE_*` env |
| Generic shell + GitLab | `codetective scan . --repo group/proj --pr 45 --publish gitlab` | Same as above |
| Scan-only / no token | `codetective scan . --full-scan --fail-on high` | Nothing — exit code still reflects findings |

### Explicit overrides

When CI env is absent or ambiguous, every input has a flag or env override — no payload rewriting needed:

| Input | Flag | Env |
|---|---|---|
| SCM provider | `--publish github\|gitlab` | — |
| Repo slug / project | `--repo` | `CODETECTIVE_REPO`, `GIT_URL`, `CI_REPOSITORY_URL` |
| PR/MR id | `--pr` | `CHANGE_ID`, `PR_NUMBER`, `CI_MERGE_REQUEST_IID`, … |
| Diff base/head | `--base`, `--head` | `CHANGE_TARGET` auto-defaults `--base` on Jenkins/generic CI |
| Commit SHA | — | `CODETECTIVE_COMMIT_SHA` (then `GIT_COMMIT`, `CI_COMMIT_SHA`, `GITHUB_SHA`) |
| Run URL | — | `CODETECTIVE_RUN_URL` (then `BUILD_URL`, `CI_PIPELINE_URL`, …) |
| Token | `--token` | `GITHUB_TOKEN`, `GITLAB_TOKEN`, `PRIVATE_TOKEN`, `CODETECTIVE_GITHUB_TOKEN` |

On Jenkins/generic CI, `--base` defaults to `CHANGE_TARGET` when unset so diff scoping works out of the box — but `CHANGE_TARGET`/`CHANGE_BRANCH` are **branch names, not SHAs**; fetch enough history first (the Jenkinsfile does this).

### Publish degradation

Publishing never masks scan results:

- **Missing/insufficient token** → warning on stderr, scanner exit code preserved (`0`/`1` unchanged).
- **Unresolved target in auto mode** → warning, publishing skipped, exit code preserved.
- **Explicit `--publish <name>` or `--check-name`** → strict: resolution/tool errors are exit `2`.
- **`--dry-run`** → renders the comment body without API calls.

### Jenkins multibranch notes

- `CHANGE_ID`, `CHANGE_TARGET`, `CHANGE_BRANCH`, `GIT_COMMIT`, `GIT_URL`, `BUILD_URL`, `JOB_NAME`, `BUILD_NUMBER`, `JENKINS_URL` are the vars codetective reads; non-multibranch (plain pipeline) jobs do not get `CHANGE_*` — use explicit flags/env there.
- The Jenkinsfile binds the SCM token via `withCredentials` (masked in logs) and exports it under both `GITHUB_TOKEN` and `GITLAB_TOKEN` — whichever provider auto-detects picks its own var.
- `gl-code-quality-report.json` is written to the repo root on GitLab publishes; archive it as a Jenkins artifact (the Jenkinsfile does) — the GitLab code-quality widget only consumes it on GitLab CI.

## Baseline: new / existing / fixed across runs

A scanner reports what is wrong *now*; a tracker also says what *changed*. `--baseline` persists finding fingerprints (`fpv1:`) plus triage verdicts in `codetective-baseline.json`, so re-runs show `🆕 N new · M existing · ✅ K fixed`, mark new findings, and list resolved ones.

```sh
codetective scan . --baseline codetective-baseline.json --update-baseline
```

| Flag / env | Meaning |
|---|---|
| `--baseline <path>` / `CODETECTIVE_BASELINE` | Baseline file to compare against (missing file = empty baseline) |
| `--baseline-ref <ref>` | Read the baseline from `git show <ref>:<path>` instead of the working tree |
| `--update-baseline` | Write the updated store after scanning (requires `--baseline`) |
| `--re-triage` | Ignore verdicts remembered in the baseline — force fresh triage decisions |
| `--fail-on-scope new\|all` | `fail_on` gates on new findings only (`new`, the default with `--baseline`) or everything (`all`) |

The store records `first_seen`/`last_seen` commit SHAs per finding and `triage_model`/`prompt_hash` provenance — a drift warning prints when remembered verdicts came from a different model or prompt.

### CI persistence patterns

- **Artifact/cache (default recommendation):** keep the baseline outside the repo — `--baseline /cache/codetective-baseline.json --update-baseline`, then upload/download it as a CI artifact or cache entry keyed by branch. Works on every CI with no repo changes.
- **Committed baseline:** check `codetective-baseline.json` into the repo. PR pipelines read the base branch's copy with `--baseline codetective-baseline.json --baseline-ref origin/main` and write the updated file with `--update-baseline`; the baseline diff then appears in the PR itself. Merge the updated file (or let a bot commit it) to keep history.
- **Scan-only:** omit `--baseline` entirely — behavior is identical to before.

### Triage interaction

A finding dropped by AI triage stays dropped across runs: the verdict is remembered by fingerprint and restored onto findings the current run did not re-triage. `--re-triage` skips the restore so every finding gets a fresh verdict (use after changing the triage model/prompt). Note that verdicts are model-dependent — the drift warning fires when `triage_model`/`prompt_hash` change.

### Fingerprint stability

`fpv1:` covers category + path + line (+ rule IDs for rule-granular categories). Moving a finding to a different line or file produces a **new** fingerprint — the old entry reports as fixed and the new one as new. This is intentional (location is part of identity) but means large refactors can look like churn; document it in team expectations.

## PR commands (`@codetective`)

PR/MR authors can steer codetective by commenting. `codetective command` parses the comment and replies via the same provider used for publishing.

| Command | Effect |
|---|---|
| `@codetective review` | Acknowledged + `action:"scan"` in the JSON output — the workflow decides whether to re-run the scan |
| `@codetective summary` | Same as `review`, for summary-only regeneration |
| `@codetective ignore <fp>` | Persists an ignore marker into the baseline file (`--baseline`/`CODETECTIVE_BASELINE`); the finding stays suppressed across re-scans. Requires a trusted author — see below |
| `@codetective configuration` | Replies with the effective profile/fail_on/path_instructions summary |
| `@codetective help` | Usage text |

Malformed or unknown commands get a reply with the error plus the help text — never silence.

**Security boundary:** the handler treats comment text as data only — it is parsed into a fixed action set, never eval'd, and never reaches config or shell. `issue_comment` workflows run on the *default branch's* workflow file, so a PR cannot change how commands are handled.

**Who may run commands:** `ignore` mutates persisted state, so on GitHub `--event-file` payloads the engine refuses it unless `comment.author_association` is `OWNER`, `MEMBER`, or `COLLABORATOR` (pass `--allow-any-author` to override after your workflow has verified permissions itself). For `--body`/GitLab flows there is no association to check — **your pipeline must verify the commenter has write access** before invoking `command` (e.g. GitHub: gate on `author_association` or the collaborator permission API; GitLab: check the note author's access level ≥ Maintainer/Developer as appropriate). Without this, anyone could `@codetective ignore` real findings on a fork PR.

### GitHub Actions: `issue_comment` trigger

```yaml
name: codetective-commands
on:
  issue_comment:
    types: [created]

jobs:
  command:
    # Only PR comments; issues have no diff to review.
    if: github.event.issue.pull_request
    runs-on: ubuntu-latest
    permissions:
      pull-requests: write
      contents: read
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with: { go-version: "1.23" }
      - run: go build -o codetective ./cmd/codetective
      - id: cmd
        env:
          GITHUB_TOKEN: ${{ secrets.GITHUB_TOKEN }}
        run: |
          ./codetective command \
            --event-file "$GITHUB_EVENT_PATH" \
            --baseline codetective-baseline.json \
            --sha "${{ github.event.pull_request.head.sha }}" \
            | tee cmd.json
          echo "action=$(jq -r .action cmd.json)" >> "$GITHUB_OUTPUT"
      # action=scan → trigger your normal scan workflow (workflow_dispatch
      # or a second job gated on steps.cmd.outputs.action == 'scan').
```

A simpler two-step variant: run `command --event-file` once, capture the JSON, and branch on `action` — `none` exits early, `scan` runs the scan job, `reply` is already posted.

**Persisting `ignore` — `actions/cache` cannot do it.** Two separate GitHub behaviors combine to make the obvious approach fail:

1. `issue_comment` is a low-trust trigger → the job gets **read-only cache access** (`Cache mode: read`), so `actions/cache/save` is silently dropped unless you set `cache-mode: write`.
2. Even with `cache-mode: write`, **caches are branch-scoped**: `issue_comment` runs on the *default branch* while `pull_request` scans run in the *PR's* cache scope, and the two cannot see each other's entries. An ignore written by the command workflow is invisible to the scan workflow (and vice versa).

The pattern that works: keep ignore markers in a **small baseline-format file committed to the default branch** (e.g. `.codetective-ignores.json`), which every workflow can read via the contents API regardless of cache scope:

- **Command workflow:** fetch the file (`gh api repos/{repo}/contents/.codetective-ignores.json?ref=<default-branch>`), run `codetective command --baseline .codetective-ignores.json`, and commit the result back with `contents: write` (the Contents API `PUT` needs the blob `sha` on updates; retry once on 409).
- **Scan workflow:** after restoring its own baseline cache, fetch the same file and merge the `ignored:true` entries into the baseline before scanning (rich entries keep their metadata; bare markers are appended). The merged baseline then round-trips through `--update-baseline`, so markers also persist inside the PR-scoped cache.

Only `ignored:true` entries matter in the ignores file — finding history (for 🆕/existing/✅ deltas) can stay in the cache/committed baseline of your choice. A working reference implementation lives in the `codetective-e2e-test` repo's `codetective-commands.yml` / `codetective-v05.yml` workflows.

**Forked PRs:** `issue_comment` on a fork runs with the base repo's token permissions — replies post as the bot account where permitted; where the token is restricted the command still degrades to a reply attempt (`posted:false` + `error` in the JSON) rather than failing the workflow.

## Troubleshooting

### Forked pull requests do not receive comments or annotations

This is expected with the default `pull_request` event: GitHub gives forked PRs a read-only token. The scan and threshold exit code still work. Do not use `pull_request_target` merely to publish comments unless you understand and mitigate the privilege-escalation risk.

### `Resource not accessible by integration`

Check workflow permissions:

```yaml
permissions:
  contents: read
  pull-requests: write
  security-events: write
  statuses: write
```

Only grant the surfaces you use. Missing publish permissions are warnings; scanner/threshold behavior is unchanged.

### SARIF does not appear in code scanning

- Public repositories are eligible.
- Private repositories need GitHub Advanced Security.
- The token needs `security-events: write`.
- Upload processing is eventually consistent; codetective intentionally does not poll it in the same run.
- Use `sarif_upload: always` only when you intentionally want upload errors/log noise on ineligible repos.

### Trivy is slow on cold runners

Cache `~/.cache/trivy` on GitHub Actions or mount `/cache/trivy` when using Docker. The examples above show both forms.

### Shallow checkout diff errors

Use `actions/checkout` with `fetch-depth: 0`. Three-dot diffs need the merge base; shallow clones often do not have it.

### Large reports or monorepos

The sticky comment is truncated safely around 60KB and keeps the summary visible. Use `paths.exclude` for generated/vendor trees and `paths.include` or per-job `path` inputs to split monorepo ownership. Inline annotations remain capped at 50; overflow stays in the summary.

### Commit status is missing

Set `check_name`, grant `statuses: write`, and ensure the scan reaches completion. The status context is exactly the `check_name` value; use that same context in branch protection.

### Jenkins: diff scoping fails with "unknown revision" or merge-base errors

`CHANGE_TARGET`/`CHANGE_BRANCH` are **branch names, not SHAs**. Three-dot diffs need the merge base, so the checkout must contain the target branch's history. The example Jenkinsfile fetches `refs/heads/$CHANGE_TARGET` and unshallows the clone — do the same in custom pipelines, or pass explicit `--base`/`--head` refs you have fetched.

### Jenkins: no comment/status on a PR build

Check that the job is a **multibranch** job — plain pipeline jobs do not get `CHANGE_ID`/`CHANGE_TARGET`/`CHANGE_BRANCH`. On non-multibranch jobs, pass the PR context explicitly: `--repo`, `--pr`, `--base`, `--head`, and the token env. Self-hosted GitHub Enterprise / GitLab instances also need explicit `--publish` plus `--repo` — host-based auto-detection only knows `github.com`/`gitlab.com`.

### Jenkins: token appears in logs or build fails on credentials

Never `echo`/`printenv` the token — Jenkins `withCredentials` already masks bound variables in console output. Export it under the provider env name (`GITHUB_TOKEN` or `GITLAB_TOKEN`) inside the container via `-e`, not on the `docker run` command line in plaintext steps. If the credential ID is wrong the step fails before scanning — that's a Jenkins config error, not a codetective failure.

### Jenkins: docker permission or cache volume errors

The agent needs Docker access (`docker` CLI + socket, or rootless Docker). `/var/run/docker.sock` mounts and named volumes like `codetective-trivy-cache` require the agent user to own them — on rootless setups use a user-namespaced volume path or `--userns=keep-id`. If the socket is unavailable, run the binary directly on the agent instead of the container image.

### Jenkins: scan-only run fails because publishing is unavailable

It shouldn't — auto mode degrades to a warning and preserves the exit code. If you see exit `2`, you likely passed explicit `--publish <name>` or `--check-name`, which are strict by design. Drop the flag or fix the token/target; `--publish none` guarantees scan-only.
