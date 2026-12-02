# codetective

**Open-source AI code review** — deterministic scanners + AI agents, one report.
An open alternative to CodeRabbit: run it locally, in CI, or self-host it.

> v0.2.x — the Go rebuild is in active development. The Python 0.1.x line
> is frozen on the `archive/0.1.x` branch.

## Quickstart

```sh
# install (linux/macos/windows, amd64+arm64)
curl -sSfL https://raw.githubusercontent.com/Eng-Elias/codetective/main/install.sh | sh

# set up your repo — interactive wizard writes codetective.yaml
cd your-repo
codetective init

# scan
codetective scan                # everything detected
codetective scan --full-scan    # force full-repo scan

# scan a pull request — only new-code findings, CI-style
codetective scan --base origin/main
```

Exit codes: `0` clean / below threshold · `1` findings at or above `fail_on` · `2` tool/infra error.

## What it does

```
your repo (+ base diff in CI)
 → opengrep + trivy + zizmor run in parallel
 → findings normalized, deduplicated, fingerprinted
 → diff-scoped to the PR's changed lines
 → one markdown report (+ json/sarif)
```

| Scanner | Covers |
|---|---|
| **opengrep** | security + performance rules from codetective's own ruleset (`rules/`) |
| **trivy** | dependency vulns, IaC misconfigurations, secrets |
| **zizmor** | GitHub Actions workflow security (auto-detected) |

Scanner binaries are downloaded automatically on first use (pinned
versions, verified) — or bring your own on `PATH`.

## Configuration

`codetective init` writes an annotated `codetective.yaml` (full reference: `docs/CONFIG.md`). Key knobs:

```yaml
thresholds:
  fail_on: high        # exit 1 at/above this severity (never = report only)
paths:
  exclude: ["**/*_test.go"]
diff:
  context_lines: 0     # widen PR scoping around hunks
publish:
  annotations: true    # inline PR review comments on exact diff lines
  sarif_upload: auto   # auto | never | always; tier-gated by repo eligibility
report:
  format: markdown     # markdown | json | sarif
```

Precedence: `--flag` > `CODETECTIVE_*` env > config file > defaults.

## GitHub Actions / CI

```yaml
- uses: actions/checkout@v4
  with: { fetch-depth: 0 }
- uses: Eng-Elias/codetective-action@v1
  with:
    token: ${{ secrets.GITHUB_TOKEN }}
    fail_on: high
```

The action installs the pinned release binary and scanners, scans the PR diff,
writes normalized SARIF, maintains one sticky PR comment, uploads SARIF to
code scanning where eligible, and uses one batched inline review as the fallback
when code scanning is unavailable. See `docs/CI.md` for inputs, outputs,
permissions, concurrency, GitLab CI, and Jenkins examples.

## Container / self-host

```sh
docker run --rm \
  -v "$PWD:/scan" \
  -v codetective-trivy-cache:/cache/trivy \
  ghcr.io/eng-elias/codetective:v0.3.1 \
  scan /scan --full-scan
```

The image contains codetective, its ruleset, and SHA256-verified pinned scanner
binaries. See `packaging/docker-compose.yml` for the cached-trivy-DB variant.
Helm/Kubernetes is part of the v1.0 self-hosted SaaS release.

## Development

```sh
make build   # bin/codetective
make test    # go test ./...
make vet
```

The project is built in rounds — see `AGENTS.md` for the architecture
pipeline and conventions. Contributions welcome; `rules/README.md`
explains how to author rules.
