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

`codetective init` writes an annotated `codetective.yaml`. Key knobs:

```yaml
thresholds:
  fail_on: high        # exit 1 at/above this severity (never = report only)
paths:
  exclude: ["**/*_test.go"]
diff:
  context_lines: 0     # widen PR scoping around hunks
report:
  format: markdown     # markdown | json | sarif
```

Precedence: `--flag` > `CODETECTIVE_*` env > config file > defaults.

## Container / self-host

```sh
docker run --rm -v "$PWD:/scan" ghcr.io/eng-elias/codetective scan /scan
```

See `packaging/docker-compose.yml` for the cached-trivy-DB variant.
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
