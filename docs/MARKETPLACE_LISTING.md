# GitHub Marketplace listing draft — codetective

> Draft copy for the [`codetective-action`](https://github.com/Eng-Elias/codetective-action) Marketplace entry.
> Keep this aligned with the action repository's `action.yml` before publishing.

## Name

codetective

## Tagline

Open-source AI-ready code review: deterministic scanner findings, SARIF, sticky PR reports, and inline annotations.

## Short description

Scan pull requests with opengrep, trivy, and zizmor; normalize and deduplicate results; publish one sticky PR comment; upload SARIF where eligible; fall back to batched inline review comments elsewhere.

## Long description

codetective is an open-source CodeRabbit-style review engine. The v0.3 GitHub Action runs deterministic scanners in parallel, normalizes SARIF into a stable finding model, diff-scopes pull-request results, and applies severity threshold gating.

Features:

- One self-updating sticky PR comment — no comment spam
- SARIF upload to GitHub code scanning on eligible repositories
- Batched inline review comments when code scanning is unavailable
- Commit statuses for branch-protection required checks
- Pinned scanner binaries with SHA256 verification
- Exit codes suitable for CI: 0 clean, 1 findings above threshold, 2 tool error
- Docker image for GitLab CI, Jenkins, and other Docker-capable CI systems

## Primary category

Code quality

## Secondary categories

Security, Continuous integration

## Branding

- Icon: `search`
- Color: `blue`

## Minimal usage

```yaml
permissions:
  contents: read
  pull-requests: write
  security-events: write
  statuses: write

steps:
  - uses: actions/checkout@v4
    with:
      fetch-depth: 0
  - uses: Eng-Elias/codetective-action@v1
    with:
      fail_on: high
      check_name: codetective
```

## Required permissions explained

- `contents: read` — checkout and diff metadata
- `pull-requests: write` — sticky comment and fallback review annotations
- `security-events: write` — optional SARIF code-scanning upload
- `statuses: write` — optional commit status when `check_name` is set

Forked pull requests receive reduced token permissions. codetective still scans and gates; publishing surfaces degrade to warnings.

## Support

Action source: `https://github.com/Eng-Elias/codetective-action`

Engine source, documentation, and issue links: `https://github.com/Eng-Elias/codetective`
