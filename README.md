# Codetective

Open-source AI code review — a CodeRabbit alternative.

> **Status:** rebuild in progress on the `dev` branch (Go). The previous
> Python implementation (0.1.x) is frozen on `archive/0.1.x`.

One review engine, three surfaces:

- **Desktop CLI** — `codetective scan` on any repo, single static binary
- **CI** — GitHub Action + container image; runs on any CI (GitLab, Jenkins, …)
- **Self-hosted SaaS** — Kubernetes/Helm (multi-tenant later)

## Pipeline

```
repo + base diff
 → scanners (opengrep, trivy, zizmor) → SARIF
 → normalize + dedup + diff-scope
 → AI review agent (opencode + per-perspective skills)
 → AI report reviewer (keep/drop verdicts)
 → publish: sticky PR comment / SARIF / markdown / exit code
```

## Build & run (dev)

```sh
make build          # bin/codetective
./bin/codetective --help
```

## Contributing

See `CONTRIBUTING.md`. Workflow: feature branch off `dev`, PR `dev → qa → main`.
