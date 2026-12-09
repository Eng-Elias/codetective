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

## Jenkins example

```groovy
pipeline {
  agent any
  stages {
    stage('codetective') {
      steps {
        sh '''
          docker run --rm \
            -v "$WORKSPACE:/scan" \
            -v codetective-trivy-cache:/cache/trivy \
            ghcr.io/eng-elias/codetective:v0.3.3 \
            scan /scan --full-scan --fail-on high
        '''
      }
    }
  }
}
```

On Jenkins pull-request jobs, `CHANGE_ID` and `GIT_COMMIT` are already understood for metadata, but PR publishing remains GitHub-only until the GitLab/platform round.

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
