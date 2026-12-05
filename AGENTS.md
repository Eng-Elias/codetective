# Codetective — Agent Context

Open-source CodeRabbit alternative. One engine, three surfaces:

- **Desktop**: single binary (`codetective scan`) for local review
- **CI**: GitHub Action + container image — runs on any CI (Jenkins, GitLab, …)
- **SaaS**: self-hosted-first managed service on Kubernetes (multi-tenant later)

## Current state

- Rebuild **in progress** in Go. The Python 0.1.x codebase is frozen on `archive/0.1.x` — do not treat it as the active codebase.
- Go module: `github.com/Eng-Elias/codetective` (Go 1.22, cobra CLI). Layout:
  `cmd/codetective`, `internal/{config,runners,model,sarif,diff,report,publish,ai}`,
  `rules/` (our opengrep ruleset), `packaging/`, `e2e/fixtures/`.
- Working through `rebuild_docs/` rounds — currently **v0.2 engine core**. Check the round file for the task list before implementing.
- Name stays `codetective`.

## Architecture (the pipeline)

```
repo + base diff
 → deterministic scanners (opengrep, trivy, zizmor) ──► raw SARIF
 → normalize + dedup + fingerprint + diff-scope
 → AI review agent (opencode + skills/toolkits per perspective)
 → AI report reviewer (keep/drop verdicts on ALL findings)
 → publish: sticky PR comment / SARIF / markdown / exit code (0/1/2)
```

- **SARIF is the common bus** — every scanner emits it; everything downstream consumes a normalized Finding.
- Wall-clock = max(scan times), scanners run in parallel.
- Scanner binaries are invoked as subprocesses only.

## Scanner stack (licenses)

| Tool | License | Notes |
|---|---|---|
| opengrep | LGPL-2.1 | Rule engine; subprocess use only, ship unmodified + attribution. We author **our own ruleset** (security + performance) — do not depend on Semgrep registry rules. |
| trivy | Apache-2.0 | vuln + misconfig + secret, single pass |
| zizmor | MIT | GitHub Actions security |
| gitleaks / osv-scanner / checkov / syft+grype | MIT / Apache | Optional config-activated plugins |

## AI layer

- **Review agent**: built on **opencode** (MIT) + skills/toolkits per perspective (security, performance, correctness, style). Future release: containerized interactive/dynamic review (run the project, validate findings at runtime).
- **Report reviewer**: triages all findings — keep/drop verdicts, re-scores, final comments.
- **Providers**: any OpenAI-compatible or Anthropic-compatible endpoint, user-configured (`codetective.yaml` / flags / env). Ollama as zero-config local default.

## Key conventions

- Exit codes: `0` clean, `1` findings above threshold, `2` tool error.
- Sticky PR comment via sentinel marker — never duplicate.
- gitleaks always `--redact`.
- Diff-scope opengrep on PRs (`--base`/`--head`), full scan only when asked.
- License policy: MIT/Apache preferred; LGPL acceptable as unmodified subprocess; AGPL tools excluded.

## Planning docs (local, gitignored)

All planning docs live in `rebuild_docs/` — intentionally not committed:
`INDEX.md` (**executable plan** — master index + per-version folders, one full plan per round),
`REBUILD_PLAN.md` (strategy), `TECH_STACK.md` (tool choices + licenses),
`RELEASE_PLAN.md` + `RELEASE_BRIEF.md` (superseded incremental plan for the Python line),
`research/scanhub-prototype/` (reference artifacts from prior research).

## Branching & workflow

Protected flow `dev → qa → main`; promote via PR. Feature work on
`v0.2-engine-core`-style branches off `dev`. Python legacy line: `archive/0.1.x`.

Verify before finishing: `make build`, `go test ./...`, `go vet ./...`.
