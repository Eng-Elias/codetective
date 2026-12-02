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

Until the dedicated action repository is published, the root action in this repository can be used as `Eng-Elias/codetective@v0.3.0` with the same inputs.

`fetch-depth: 0` is required for reliable pull-request diff scoping. Without the merge base, `--base` can fail on shallow checkouts.

### Action inputs

| Input | Default | Meaning |
|---|---:|---|
| `token` | `github.token` | Token used for the sticky PR comment |
| `version` | `v0.3.0` | Pinned codetective release binary |
| `scanners` | all enabled | Comma-separated scanner selection |
| `fail_on` | `high` | Exit 1 at or above this severity |
| `base` | PR base SHA | Diff base ref/SHA |
| `head` | PR head SHA | Diff head ref/SHA |
| `format` | `markdown` | Report file format: `markdown`, `json`, `sarif` |
| `publish` | `true` | Post/update the sticky comment on PR events |
| `annotations` | config/default `true` | Post one batched review with inline diff comments (`true`/`false`) |
| `sarif_upload` | config/default `auto` | Upload normalized SARIF to code scanning (`auto`/`never`/`always`) |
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

Forked pull requests receive a read-only GitHub token. Codetective still prints the report and exits according to findings; comment, annotation, and SARIF publishing degrade to warnings when GitHub rejects the writes.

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

Action inputs override the config for `scanners`, `fail_on`, output format, annotations, and SARIF upload when set. Config path excludes and diff context are still respected.

## Docker image

The image contains `codetective`, the ruleset, and SHA256-verified pinned builds of opengrep, trivy, and zizmor:

```sh
docker run --rm \
  -v "$PWD:/scan" \
  -v codetective-trivy-cache:/cache/trivy \
  ghcr.io/eng-elias/codetective:v0.3.0 \
  scan /scan --full-scan
```

`ghcr.io/eng-elias/codetective:latest` tracks the newest release; use the version tag for reproducible CI.

## GitLab CI example

Publishing is GitHub-only in v0.3, but the Docker image works for scanning and threshold gating on GitLab:

```yaml
codetective:
  image:
    name: ghcr.io/eng-elias/codetective:v0.3.0
    entrypoint: [""]
  stage: test
  script:
    - codetective scan "$CI_PROJECT_DIR" --full-scan --fail-on high
  cache:
    key: codetective-trivy
    paths:
      - .cache/trivy
  variables:
    TRIVY_CACHE_DIR: "$CI_PROJECT_DIR/.cache/trivy"
```

For merge requests, replace `--full-scan` with `--base "$CI_MERGE_REQUEST_DIFF_BASE_SHA"` when that variable is available and the checkout contains enough history.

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
            ghcr.io/eng-elias/codetective:v0.3.0 \
            scan /scan --full-scan --fail-on high
        '''
      }
    }
  }
}
```

On Jenkins pull-request jobs, `CHANGE_ID` and `GIT_COMMIT` are already understood for metadata, but PR publishing remains GitHub-only until the GitLab/platform round.
